package sshcloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func listenLoopback(t *testing.T) (net.Listener, Target) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener, Target{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: "ubuntu"}
}

func TestDialDoesNotWaitForASilentHost(t *testing.T) {
	_, target := listenLoopback(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, _, err := Dial(ctx, target, Credential{Method: "password", Password: "secret"}, "")
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Dial succeeded without an SSH server")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Dial is still waiting for the handshake")
	}
}

// The dial deadline must not outlive the handshake: a stop waits for the whole
// termination grace on the same connection.
func TestConnectionOutlivesTheDialDeadline(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	listener, target := listenLoopback(t)
	go func() {
		network, err := listener.Accept()
		if err != nil {
			return
		}
		_, channels, requests, err := ssh.NewServerConn(network, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			channel, requests, err := incoming.Accept()
			if err != nil {
				return
			}
			for request := range requests {
				_ = request.Reply(true, nil)
				if request.Type == "exec" {
					_, _ = channel.Write([]byte("still here"))
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
					_ = channel.Close()
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, fingerprint, err := Dial(ctx, target, Credential{Method: "password", Password: "secret"}, ssh.FingerprintSHA256(signer.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) {
		t.Fatalf("fingerprint = %q", fingerprint)
	}
	<-ctx.Done()
	time.Sleep(100 * time.Millisecond) // The socket deadline has its own timer.
	if output, err := conn.Run(context.Background(), "true", 64); err != nil || output != "still here" {
		t.Fatalf("command after the dial deadline = %q err=%v", output, err)
	}
}
