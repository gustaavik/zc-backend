// Package mail sends plain-text email over SMTP (Mailpit locally).
package mail

import (
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

type SMTP struct {
	Addr, User, Pass, From string
}

func (s SMTP) Send(to, subject, body string) error {
	if strings.ContainsAny(to+subject, "\r\n") {
		return fmt.Errorf("header injection")
	}
	msg := "From: " + s.From + "\r\nTo: " + to + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", subject) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body
	var a smtp.Auth
	if s.User != "" {
		host, _, _ := strings.Cut(s.Addr, ":")
		a = smtp.PlainAuth("", s.User, s.Pass, host)
	}
	from, err := mail.ParseAddress(s.From) // envelope wants the bare address
	if err != nil {
		return err
	}
	return s.deliver(a, from.Address, to, []byte(msg))
}

// timeout is for one whole delivery: requests wait for some mails.
var timeout = 20 * time.Second

// deliver is smtp.SendMail with a deadline, which that has no way to set.
func (s SMTP) deliver(a smtp.Auth, from, to string, msg []byte) error {
	conn, err := net.DialTimeout("tcp", s.Addr, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout))
	host, _, _ := net.SplitHostPort(s.Addr)
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if a != nil {
		if err := c.Auth(a); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	c.Quit() // the server has the mail by now
	return nil
}
