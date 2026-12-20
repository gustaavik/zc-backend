// Package mail sends plain-text email over SMTP (Mailpit locally).
package mail

import (
	"fmt"
	"mime"
	"net/mail"
	"net/smtp"
	"strings"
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
	return smtp.SendMail(s.Addr, a, from.Address, []string{to}, []byte(msg))
}
