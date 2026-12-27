package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"golang.org/x/crypto/ssh"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in loopback transport test. Only the fixed runner command can be run.
func TestSSHRunnerLoopback(t *testing.T) {
	bin := os.Getenv("KIKI_TEST_REMOTE_RUN")
	if bin == "" {
		t.Skip("requires remote-run, OpenSSH client and Ansible")
	}
	root := t.TempDir()
	t.Setenv("DATA_DIR", root)
	write := func(name string, data []byte) string {
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	if err := os.MkdirAll(filepath.Join(root, "jobs", "test"), 0700); err != nil {
		t.Fatal(err)
	}
	write("jobs/test/playbook.yml", []byte("- hosts: isolated\n  gather_facts: false\n  tasks:\n    - ansible.builtin.ping: {}\n"))
	inv := write("inventory.yml", []byte("all:\n  children:\n    isolated:\n      hosts:\n        local_fixture:\n          ansible_connection: local\n"))
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(host)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	privateBlock, err := ssh.MarshalPrivateKey(priv, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	key := write("client", pem.EncodeToMemory(privateBlock))
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() != "fixture" || string(k.Marshal()) != string(client.Marshal()) {
			return nil, fmt.Errorf("unknown key")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	known := write("known_hosts", []byte(fmt.Sprintf("[127.0.0.1]:%d %s", port, ssh.MarshalAuthorizedKey(signer.PublicKey()))))
	conf := write("config", []byte(fmt.Sprintf("Host qa-worker\n HostName 127.0.0.1\n Port %d\n User fixture\n IdentitiesOnly yes\n IdentityFile %s\n UserKnownHostsFile %s\n", port, key, known)))
	t.Setenv("KIKI_VAULT_FILES", "")
	for i, operation := range []string{"dryrun", "run", "dryrun", "run"} {
		if i == 2 {
			password := write("vault-key", []byte(rand.Text()+"\n"))
			t.Setenv("KIKI_VAULT_FILES", fmt.Sprintf(`{"fixture":%q}`, password))
			encrypt := exec.Command("ansible-vault", "encrypt_string", "--stdin-name", "fixture_secret")
			encrypt.Env = append(os.Environ(), "ANSIBLE_VAULT_PASSWORD_FILE="+password)
			encrypt.Stdin = strings.NewReader(rand.Text())
			ciphertext, err := encrypt.Output()
			if err != nil {
				t.Fatal(err)
			}
			play := "- hosts: isolated\n  gather_facts: false\n  vars:\n    " + strings.ReplaceAll(strings.TrimSpace(string(ciphertext)), "\n", "\n    ") + "\n  tasks:\n    - ansible.builtin.assert:\n        that: fixture_secret | length > 20\n"
			write("jobs/test/playbook.yml", []byte(play))
		}
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(40 * time.Second))
			server, channels, requests, err := ssh.NewServerConn(conn, cfg)
			if err != nil {
				return
			}
			defer server.Close()
			go ssh.DiscardRequests(requests)
			incoming := <-channels
			if incoming == nil || incoming.ChannelType() != "session" {
				return
			}
			ch, events, err := incoming.Accept()
			if err != nil {
				return
			}
			defer ch.Close()
			for event := range events {
				var payload struct{ Command string }
				if event.Type != "exec" || ssh.Unmarshal(event.Payload, &payload) != nil || payload.Command != "kiki-remote-run" {
					event.Reply(false, nil)
					continue
				}
				event.Reply(true, nil)
				worker := exec.Command(bin)
				worker.Env = append(os.Environ(), "KIKI_REMOTE_HOSTS="+inv, "KIKI_REMOTE_INVENTORY=fixture", "KIKI_REMOTE_GROUP=isolated")
				worker.Stdin = ch
				worker.Stdout = ch
				worker.Stderr = ch.Stderr()
				var code uint32
				if worker.Run() != nil {
					code = 1
				}
				ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
				ch.Close()
				server.Wait()
				return
			}
		}()
		cmd, err := remoteJobCommand(t.Context(), "qa-worker", jobRecord{ID: "test", Inventory: "fixture", Group: "isolated"}, operation, 25)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Args = append([]string{"ssh", "-F", conf}, cmd.Args[1:]...)
		output, err := cmd.CombinedOutput()
		if i >= 2 {
			if err != nil || len(output) != 0 {
				t.Fatalf("vault %s: err=%v output bytes=%d", operation, err, len(output))
			}
			continue
		}
		if err != nil || !strings.Contains(string(output), "ok=1") || !strings.Contains(string(output), "changed=0") {
			t.Fatalf("%s: %s %v", operation, output, err)
		}
	}
}
