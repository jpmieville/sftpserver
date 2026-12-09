package main

// An example SFTP server implementation using the golang SSH package.
// Serves files from a defined root directory.

import (
	"crypto/rand"
	"crypto/subtle"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	readOnly    bool
	debugStderr bool
	sftpRoot    string
	host        string
	port        string
	user        string
	pass        string
	keyFile     string
	rootDir     *os.Root
	debugStream io.Writer
	infoLog     *log.Logger
	errorLog    *log.Logger
)

// Based on example server code from golang.org/x/crypto/ssh and server_standalone
func main() {
	infoLog = log.New(os.Stdout, "INFO\t", log.Ldate|log.Ltime)
	errorLog = log.New(os.Stderr, "ERROR\t", log.Ldate|log.Ltime|log.Lshortfile)

	flag.BoolVar(&readOnly, "R", false, "Read-only server")
	flag.BoolVar(&debugStderr, "e", false, "Enable debug logging to stderr")
	flag.StringVar(&sftpRoot, "root", "./in", "SFTP root directory")
	flag.StringVar(&host, "host", "0.0.0.0", "Host to listen on")
	flag.StringVar(&port, "port", "2022", "Port to listen on")
	flag.StringVar(&user, "user", "oracle", "Username for authentication")
	flag.StringVar(&pass, "pass", "", "Password for authentication. If not set, a random one is generated.")
	flag.StringVar(&keyFile, "keyfile", "id_rsa", "Path to SSH private key")
	flag.Parse()

	if pass == "" {
		const passwordLength = 16
		const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		b := make([]byte, passwordLength)
		for i := range b {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
			if err != nil {
				errorLog.Fatalf("Failed to generate random password: %v", err)
			}
			b[i] = chars[n.Int64()]
		}
		pass = string(b)
		infoLog.Println("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!")
		infoLog.Printf("!!! No password provided. Using randomly generated password: %s", pass)
		infoLog.Println("!!! Use the -pass flag to set a permanent password.")
		infoLog.Println("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!")
	}

	// Read SSH private key before changing directory (line 74)
	// This ensures relative key file paths work correctly
	privateBytes, err := os.ReadFile(keyFile)
	if err != nil {
		errorLog.Fatalf("Failed to load private key from %s: %v", keyFile, err)
	}

	private, err := ssh.ParsePrivateKey(privateBytes)
	if err != nil {
		errorLog.Fatal("Failed to parse private key", err)
	}

	// Setup SFTP root directory. This is a process-wide operation.
	if _, err := os.Stat(sftpRoot); os.IsNotExist(err) {
		if err := os.MkdirAll(sftpRoot, 0755); err != nil {
			errorLog.Fatalf("Failed to create root directory %s: %v", sftpRoot, err)
		}
		infoLog.Printf("Created directory '%s'", sftpRoot)
	}
	rootDir, err = os.OpenRoot(sftpRoot)
	if err != nil {
		errorLog.Fatalf("Failed to open root directory %s: %v", sftpRoot, err)
	}
	defer rootDir.Close()
	absRoot, err := filepath.Abs(sftpRoot)
	if err != nil {
		absRoot = sftpRoot
	}
	infoLog.Printf("SFTP root is '%s' (clients are confined to it)", absRoot)

	infoLog.Printf("Read-only server: %v", readOnly)
	infoLog.Printf("Debug logging: %v", debugStderr)

	debugStream = io.Discard
	if debugStderr {
		debugStream = os.Stderr
	}

	// An SSH server is represented by a ServerConfig, which holds
	// certificate details and handles authentication of ServerConns.
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, passwordBytes []byte) (*ssh.Permissions, error) {
			fmt.Fprintf(debugStream, "Login attempt for user %s\n", c.User())
			// Use constant-time comparison to prevent timing attacks.
			userMatch := subtle.ConstantTimeCompare([]byte(c.User()), []byte(user)) == 1
			passMatch := subtle.ConstantTimeCompare(passwordBytes, []byte(pass)) == 1

			if userMatch && passMatch {
				return nil, nil
			}
			return nil, fmt.Errorf("password rejected for %q", c.User())
		},
	}

	config.AddHostKey(private)

	// Once a ServerConfig has been configured, connections can be
	// accepted.
	addr := net.JoinHostPort(host, port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		errorLog.Fatalf("Failed to listen for connection on %s: %v", addr, err)
	}
	infoLog.Printf("Listening on %s", addr)
	for {
		nConn, err := listener.Accept()
		if err != nil {
			errorLog.Printf("Failed to accept incoming connection: %v", err)
			continue // Continue accepting connections
		}
		// Handle each connection in its own goroutine so that a slow or
		// stalled handshake never blocks other clients from connecting.
		go handleConn(nConn, config)
	}

}

// handshakeTimeout bounds how long a client may take to complete the SSH
// handshake and authenticate.
const handshakeTimeout = 30 * time.Second

// handleConn performs the SSH handshake on nConn and serves its channels
// until the client disconnects.
func handleConn(nConn net.Conn, config *ssh.ServerConfig) {
	if err := nConn.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		errorLog.Printf("Failed to set handshake deadline for %s: %v", nConn.RemoteAddr(), err)
		nConn.Close()
		return
	}

	// Before use, a handshake must be performed on the incoming net.Conn.
	sconn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		errorLog.Printf("Failed to handshake with %s: %v", nConn.RemoteAddr(), err)
		nConn.Close()
		return
	}
	defer sconn.Close()

	// Authenticated: remove the deadline so long transfers and idle
	// sessions are not cut off.
	if err := nConn.SetDeadline(time.Time{}); err != nil {
		errorLog.Printf("Failed to clear deadline for %s: %v", sconn.RemoteAddr(), err)
		return
	}
	infoLog.Printf("Login successful for user: %s from %s", sconn.User(), sconn.RemoteAddr())

	// The incoming Request channel must be serviced.
	// Discard all global out-of-band Requests.
	go ssh.DiscardRequests(reqs)
	// Serve channels until the connection is closed.
	handleChannels(chans)
	infoLog.Printf("Connection closed for user: %s from %s", sconn.User(), sconn.RemoteAddr())
}
