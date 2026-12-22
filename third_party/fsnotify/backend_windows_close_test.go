//go:build windows

package fsnotify

import (
	"errors"
	"testing"
)

func TestSendErrorPreservesCloseRequest(t *testing.T) {
	closeReply := make(chan error)
	w := &readDirChangesW{
		Errors: make(chan error),
		done:   make(chan chan<- error, 1),
	}
	w.done <- closeReply

	if w.sendError(errors.New("pending error")) {
		t.Fatal("sendError() = true, want false while closing")
	}
	select {
	case got := <-w.done:
		if got != closeReply {
			t.Fatal("sendError() replaced the close reply")
		}
	default:
		t.Fatal("sendError() consumed the close request")
	}
}
