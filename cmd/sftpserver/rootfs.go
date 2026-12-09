package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pkg/sftp"
)

// rootFS serves SFTP requests from a single directory tree. Every client path
// is interpreted relative to that directory, and all file system access goes
// through os.Root, which refuses any path (including symlinks and "..") that
// would resolve outside of it. Clients therefore see the root directory as "/".
type rootFS struct {
	root     *os.Root
	readOnly bool
}

// newHandlers returns the sftp.Handlers backed by root.
func newHandlers(root *os.Root, readOnly bool) sftp.Handlers {
	fs := &rootFS{root: root, readOnly: readOnly}
	return sftp.Handlers{FileGet: fs, FilePut: fs, FileCmd: fs, FileList: fs}
}

// localPath converts a cleaned, absolute SFTP path ("/a/b") into a path
// relative to the root ("a\b" on Windows), suitable for os.Root methods.
func localPath(p string) (string, error) {
	rel := strings.TrimPrefix(path.Clean("/"+p), "/")
	if rel == "" {
		return ".", nil
	}
	// Reject drive letters and NTFS alternate data streams ("file:stream").
	if strings.ContainsRune(rel, ':') {
		return "", &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
	}
	return filepath.FromSlash(rel), nil
}

// openFlags converts SFTP open flags into os.OpenFile flags.
func openFlags(f sftp.FileOpenFlags) int {
	writing := f.Write || f.Append || f.Creat || f.Trunc
	var flag int
	switch {
	case f.Read && writing:
		flag = os.O_RDWR
	case writing:
		flag = os.O_WRONLY
	default:
		flag = os.O_RDONLY
	}
	// O_APPEND is deliberately not mapped: SFTP clients send explicit write
	// offsets, and Go forbids WriteAt on files opened with O_APPEND.
	if f.Creat {
		flag |= os.O_CREATE
	}
	if f.Trunc {
		flag |= os.O_TRUNC
	}
	if f.Excl {
		flag |= os.O_EXCL
	}
	return flag
}

func (fs *rootFS) open(r *sftp.Request) (*os.File, error) {
	fmt.Fprintf(debugStream, "%s %s\n", r.Method, r.Filepath)
	name, err := localPath(r.Filepath)
	if err != nil {
		return nil, err
	}
	return fs.root.OpenFile(name, openFlags(r.Pflags()), 0644)
}

// Fileread implements sftp.FileReader.
func (fs *rootFS) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	return fs.open(r)
}

// Filewrite implements sftp.FileWriter.
func (fs *rootFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if fs.readOnly {
		return nil, sftp.ErrSSHFxPermissionDenied
	}
	return fs.open(r)
}

// OpenFile implements sftp.OpenFileWriter (files opened for read and write).
func (fs *rootFS) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	if fs.readOnly {
		return nil, sftp.ErrSSHFxPermissionDenied
	}
	return fs.open(r)
}

// Filecmd implements sftp.FileCmder.
func (fs *rootFS) Filecmd(r *sftp.Request) error {
	fmt.Fprintf(debugStream, "%s %s %s\n", r.Method, r.Filepath, r.Target)
	if fs.readOnly {
		return sftp.ErrSSHFxPermissionDenied
	}
	name, err := localPath(r.Filepath)
	if err != nil {
		return err
	}

	switch r.Method {
	case "Setstat":
		return fs.setstat(name, r)
	case "Rename":
		target, err := localPath(r.Target)
		if err != nil {
			return err
		}
		return fs.root.Rename(name, target)
	case "Rmdir":
		info, err := fs.root.Lstat(name)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return &os.PathError{Op: "rmdir", Path: r.Filepath, Err: errors.New("not a directory")}
		}
		return fs.root.Remove(name)
	case "Remove":
		info, err := fs.root.Lstat(name)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return &os.PathError{Op: "remove", Path: r.Filepath, Err: errors.New("is a directory")}
		}
		return fs.root.Remove(name)
	case "Mkdir":
		return fs.root.Mkdir(name, 0755)
	default:
		// Symlink and Link are not supported.
		return sftp.ErrSSHFxOpUnsupported
	}
}

func (fs *rootFS) setstat(name string, r *sftp.Request) error {
	flags := r.AttrFlags()
	attrs := r.Attributes()
	if flags.Size {
		f, err := fs.root.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		err = f.Truncate(int64(attrs.Size))
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	if flags.Permissions {
		if err := fs.root.Chmod(name, attrs.FileMode()); err != nil {
			return err
		}
	}
	if flags.Acmodtime {
		if err := fs.root.Chtimes(name, attrs.AccessTime(), attrs.ModTime()); err != nil {
			return err
		}
	}
	// UID/GID changes are ignored: they have no meaning on Windows.
	return nil
}

// Filelist implements sftp.FileLister.
func (fs *rootFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	fmt.Fprintf(debugStream, "%s %s\n", r.Method, r.Filepath)
	name, err := localPath(r.Filepath)
	if err != nil {
		return nil, err
	}

	switch r.Method {
	case "List":
		dir, err := fs.root.Open(name)
		if err != nil {
			return nil, err
		}
		entries, err := dir.Readdir(-1)
		if closeErr := dir.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
		return listerAt(entries), nil
	case "Stat":
		info, err := fs.root.Stat(name)
		if err != nil {
			return nil, err
		}
		return listerAt{info}, nil
	default:
		// Readlink is not supported.
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

// Lstat implements sftp.LstatFileLister.
func (fs *rootFS) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	fmt.Fprintf(debugStream, "%s %s\n", r.Method, r.Filepath)
	name, err := localPath(r.Filepath)
	if err != nil {
		return nil, err
	}
	info, err := fs.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	return listerAt{info}, nil
}

// listerAt implements sftp.ListerAt over a fixed slice of entries.
type listerAt []os.FileInfo

func (l listerAt) ListAt(dst []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[offset:])
	if n < len(dst) {
		return n, io.EOF
	}
	return n, nil
}
