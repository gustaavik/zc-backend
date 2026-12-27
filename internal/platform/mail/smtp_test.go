package mail

import (
	"net"
	"testing"
	"time"
)

// A mail server that accepts the connection and never answers must not hold a request forever.
func TestSendGivesUpOnASilentServer(t *testing.T) {
	timeout = 100 * time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() { done <- SMTP{Addr: l.Addr().String(), From: "Z <z@t.dk>"}.Send("a@t.dk", "Hej", "x") }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("reported as sent")
		}
	case <-time.After(5 * time.Second):
		t.Error("still waiting")
	}
}
