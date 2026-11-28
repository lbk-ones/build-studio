package studio

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFTPUploadPublishesCompletedFile(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	type result struct{ data, target string }
	uploaded := make(chan result, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		reply := func(value string) { _, _ = fmt.Fprint(conn, value+"\r\n") }
		reply("220 Test FTP")
		var dataListener *net.TCPListener
		var data, temp string
		var created bool
		reader := bufio.NewScanner(conn)
		for reader.Scan() {
			command, arg, _ := strings.Cut(reader.Text(), " ")
			switch command {
			case "USER":
				reply("331 Password required")
			case "PASS":
				reply("230 Login successful")
			case "FEAT":
				reply("211 No features")
			case "TYPE":
				reply("200 Type set")
			case "CWD":
				if created {
					reply("250 Directory changed")
				} else {
					reply("550 Directory missing")
				}
			case "MKD":
				created = true
				reply("257 Directory created")
			case "EPSV":
				dataListener, err = net.ListenTCP("tcp", &net.TCPAddr{
					IP: net.IPv4(127, 0, 0, 1),
				})
				if err != nil {
					reply("425 Cannot open data connection")
					return
				}
				defer dataListener.Close()
				_ = dataListener.SetDeadline(time.Now().Add(5 * time.Second))
				reply(fmt.Sprintf("229 Entering Extended Passive Mode (|||%d|)", dataListener.Addr().(*net.TCPAddr).Port))
			case "STOR":
				reply("150 Opening data connection")
				dataConn, err := dataListener.Accept()
				if err != nil {
					return
				}
				_ = dataConn.SetDeadline(time.Now().Add(5 * time.Second))
				content, err := io.ReadAll(dataConn)
				dataConn.Close()
				if err != nil {
					return
				}
				data, temp = string(content), arg
				reply("226 Transfer complete")
			case "RNFR":
				if arg == temp && strings.Contains(temp, ".build-studio-") {
					reply("350 File exists")
				} else {
					reply("550 File missing")
				}
			case "RNTO":
				uploaded <- result{
					data,
					arg,
				}
				reply("250 File renamed")
			case "QUIT":
				reply("221 Bye")
				return
			default:
				reply("502 Command unsupported")
			}
		}
	}()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	output, err := s.openLog(id(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "release.txt"), []byte("complete FTP file"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	err = uploadFiles(ctx, work, map[string]string{"protocol": "ftp", "source": "*.txt", "directory": "/publish"},
		Credential{
			Host:     listener.Addr().String(),
			Username: "test",
		}, credentialSecret{
			Secret: "local-test",
		}, output)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-uploaded:
		if got.data != "complete FTP file" || got.target != "/publish/release.txt" {
			t.Fatalf("unexpected FTP upload: %+v", got)
		}
	default:
		t.Fatal("FTP did not publish a completed file")
	}
}
