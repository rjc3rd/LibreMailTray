// Command devserver is a practice IMAP server for trying Libre Mail Tray
// without a real mailbox. It listens on 127.0.0.1 only, with a throwaway
// certificate (run the app with LIBRE_MAIL_TRAY_DEV_INSECURE=1 to accept it).
// User "username", password "password". Type a subject and press Enter to
// deliver a new unread message to INBOX; "read" marks everything as read.
package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
)

type updBackend struct {
	*memory.Backend
	ch chan backend.Update
}

func (b *updBackend) Updates() <-chan backend.Update { return b.ch }

func main() {
	addr := flag.String("addr", "127.0.0.1:1993", "address to listen on")
	flag.Parse()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	be := &updBackend{Backend: memory.New(), ch: make(chan backend.Update, 16)}
	s := server.New(be)
	ln, err := tls.Listen("tcp", *addr, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go s.Serve(ln)
	fmt.Println("practice IMAP server on", *addr, "(user: username, password: password)")

	do := func(fn func(c *client.Client)) {
		c, err := client.DialTLS(*addr, &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			fmt.Println(err)
			return
		}
		defer c.Logout()
		if err := c.Login("username", "password"); err != nil {
			fmt.Println(err)
			return
		}
		fn(c)
		be.ch <- &backend.StatusUpdate{Update: backend.NewUpdate("username", "INBOX"),
			StatusResp: &imap.StatusResp{Type: imap.StatusRespOk, Info: "changed"}}
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
		case line == "read":
			do(func(c *client.Client) {
				c.Select("INBOX", false)
				set, _ := imap.ParseSeqSet("1:*")
				c.Store(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.SeenFlag}, nil)
			})
			fmt.Println("marked everything as read")
		case strings.HasPrefix(line, "folder "):
			name := strings.TrimPrefix(line, "folder ")
			do(func(c *client.Client) { c.Create(name) })
			fmt.Println("created folder", name)
		default:
			do(func(c *client.Client) {
				body := "From: Practice Sender <sender@example.org>\r\nTo: you@example.org\r\nSubject: " + line + "\r\n\r\nHello\r\n"
				c.Append("INBOX", nil, time.Now(), strings.NewReader(body))
			})
			fmt.Println("delivered:", line)
		}
	}
	select {}
}
