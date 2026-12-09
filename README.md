# SFTP Server & Key Generator

A lightweight, configurable SFTP server written in Go, designed for testing, internal development, and validating SFTP client implementations. This project also includes a utility for generating RSA SSH key pairs.

**Note:** This server is intended for development and testing purposes. While it supports configuration via flags, please review security requirements before using it in a production environment.

## Features

* **Single User, Password Only**: The server accepts exactly one username and password. Public key authentication is not supported (see [Authentication](#authentication)).
* **Configurable**: Customize listening address, port, credentials, and root directory via command-line flags.
* **Cross-Platform**: Works on Windows, Linux, and macOS.
* **Root Directory Jail**: Clients see the root directory as `/` and cannot read or write anything outside of it (see [Root directory confinement](#root-directory-confinement)).
* **Concurrent Connections**: Each connection is handled in its own goroutine, so several clients can log in and transfer files at the same time.
* **Handshake Timeout**: A client must complete the SSH handshake and authenticate within 30 seconds, so a stalled or idle connection cannot hold resources indefinitely.
* **Read-Only Mode**: Optional flag to restrict clients to read operations.
* **Key Generator**: Includes a tool to generate RSA private/public key pairs.

## Building

Building requires Go 1.25 or later. To compile the binaries, run the following commands from the project root:

```bash
    go build ./cmd/sftpserver/
    go build ./cmd/keygen/
```

## Usage

### 1. Generate SSH Keys

The SFTP server requires an SSH private key to start. You can use the included `keygen` tool to generate one.

```bash
# Generate a key pair (defaults to ./id_rsa and ./id_rsa.pub)
./keygen

# Or specify output files and bit size
./keygen -o my_key -pub my_key.pub -b 2048
```

**Keygen Flags:**

* `-o`: Path to save the private key (default "id_rsa")
* `-pub`: Path to save the public key (default "id_rsa.pub")
* `-b`: Number of bits for the key (default 4096)

### 2. Run the SFTP Server

Once you have a private key (default expected is `id_rsa` in the current directory), you can start the server.

```bash
# Run with a randomly generated password (user: oracle, port: 2022)
# The server will print the generated password to the console on startup.
./sftpserver

# Run with custom configuration
./sftpserver -port 2222 -user myuser -pass mypassword -root ./files -R
```

**Server Flags:**

* `-host`: Host to listen on (default "0.0.0.0")
* `-port`: Port to listen on (default "2022")
* `-user`: Username for authentication (default "oracle")
* `-pass`: Password for authentication. If not provided, a random password will be generated and printed on startup.
* `-root`: SFTP root directory (default "./in"). The server will create this directory if it doesn't exist. Clients are confined to it.
* `-keyfile`: Path to SSH private key (default "id_rsa")
* `-R`: Enable read-only server mode (default false)
* `-e`: Enable debug logging to stderr (default false)

### 3. Connect with a Client

You can connect using any standard SFTP client.

```bash
sftp -P 2022 oracle@localhost
```

Once connected, the working directory is `/`, which is the server's root directory:

```text
sftp> put report.txt
Uploading report.txt to /report.txt
```

## Authentication

The server serves a single user, set with `-user` and `-pass`. Password authentication is the only supported method:

* Only one username/password pair is accepted; there is no way to configure additional users.
* Public key authentication is not supported: client keys (for example `~/.ssh/id_rsa` or an `authorized_keys` file) are ignored, and clients must log in with the password.
* Keyboard-interactive authentication is not supported either. Most clients fall back to password authentication automatically.

The private key given with `-keyfile` is only the server's **host key**, which clients use to verify the server's identity. It is not used to authenticate clients.

## Root directory confinement

All file operations go through Go's [`os.Root`](https://pkg.go.dev/os#Root), which refuses any path that would resolve outside the root directory:

* Paths are resolved relative to the root: `../file.txt` and `/../file.txt` both refer to `file.txt` in the root directory.
* Absolute local paths such as `/C:/Windows` or `/etc` are not reachable.
* Symbolic links inside the root cannot be used to escape it.

The following operations are not supported:

* Creating symbolic or hard links, and reading link targets.
* Changing file ownership (`chown`/`chgrp`). These requests are ignored.

## Acknowledgements

This project is based on the example server code from the pkg/sftp library and the Go SSH package.
