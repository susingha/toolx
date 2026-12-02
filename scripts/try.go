package main

import (
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
	"log"
	"net"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

// User represents a custom application-level user
type User struct {
	Username  string
	Password  string
	PublicKey ssh.PublicKey
	Role      string
}

// Custom user store (replace with DB or config lookup)
var users = map[string]User{
	"alice": {
		Username: "alice",
		Password: "secretpassword",
		Role:     "admin",
	},
	"bob": {
		Username: "bob",
		Password: "bobpassword",
		Role:     "viewer",
	},
}

func main() {
	config := &ssh.ServerConfig{
		// Password authentication callback
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			user, exists := users[c.User()]
			if !exists || user.Password != string(pass) {
				return nil, fmt.Errorf("invalid credentials for %q", c.User())
			}
			// Store custom metadata in Permissions to pass to the session handler
			return &ssh.Permissions{
				Extensions: map[string]string{
					"username": user.Username,
					"role":     user.Role,
				},
			}, nil
		},

		// Public key authentication callback
		PublicKeyCallback: func(c ssh.ConnMetadata, pubKey ssh.PublicKey) (*ssh.Permissions, error) {
			user, exists := users[c.User()]
			if !exists || user.PublicKey == nil {
				return nil, fmt.Errorf("unknown user or no key configured for %q", c.User())
			}
			if string(user.PublicKey.Marshal()) == string(pubKey.Marshal()) {
				return &ssh.Permissions{
					Extensions: map[string]string{
						"username": user.Username,
						"role":     user.Role,
					},
				}, nil
			}
			return nil, fmt.Errorf("public key mismatch for %q", c.User())
		},
	}

	// Generate an ephemeral host key (in production, load a persistent key from disk)
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal("Failed to generate host key:", err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		log.Fatal("Failed to create signer:", err)
	}
	config.AddHostKey(signer)

	listener, err := net.Listen("tcp", "0.0.0.0:2222")
	if err != nil {
		log.Fatal("Failed to listen on 2222:", err)
	}
	log.Println("Listening on 0.0.0.0:2222...")

	for {
		nConn, err := listener.Accept()
		if err != nil {
			log.Println("Failed to accept incoming connection:", err)
			continue
		}
		go handleConnection(nConn, config)
	}
}

func handleConnection(nConn net.Conn, config *ssh.ServerConfig) {
	// Perform SSH handshake and authenticate against our custom callbacks
	conn, chans, reqs, err := ssh.NewServerConn(nConn, config)
	if err != nil {
		log.Printf("Handshake failed: %v", err)
		return
	}
	defer conn.Close()

	username := conn.Permissions.Extensions["username"]
	role := conn.Permissions.Extensions["role"]
	log.Printf("User %s (role: %s) logged in from %s", username, role, conn.RemoteAddr())

	// Discard global out-of-band requests
	go ssh.DiscardRequests(reqs)

	// Service incoming channels
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}

		channel, requests, err := newChannel.Accept()
		if err != nil {
			log.Printf("Could not accept channel: %v", err)
			continue
		}

		go handleSession(channel, requests, username, role)
	}
}

func handleSession(channel ssh.Channel, requests <-chan *ssh.Request, username, role string) {
	defer channel.Close()

	// Handle session requests (pty-req, shell, exec)
	for req := range requests {
		switch req.Type {
		case "pty-req":
			req.Reply(true, nil)
		case "shell":
			req.Reply(true, nil)
			go runInteractiveShell(channel, username, role)
		case "exec":
			// Command payload starts after a 4-byte length prefix
			cmd := string(req.Payload[4:])
			req.Reply(true, nil)
			fmt.Fprintf(channel, "Executed '%s' as %s (%s)\r\n", cmd, username, role)
			channel.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
			channel.Close()
			return
		default:
			req.Reply(false, nil)
		}
	}
}

func runInteractiveShell(channel ssh.Channel, username, role string) {
	defer channel.Close()
	t := term.NewTerminal(channel, fmt.Sprintf("%s@custom-ssh> ", username))
	fmt.Fprintf(t, "Welcome %s! Your role is: %s. Type 'exit' to quit.\r\n", username, role)

	for {
		line, err := t.ReadLine()
		if err == io.EOF || strings.TrimSpace(line) == "exit" {
			break
		}
		if err != nil {
			break
		}
		fmt.Fprintf(t, "You ran: %s\r\n", line)
	}
}
