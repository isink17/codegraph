package watcher

import (
	"errors"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestCloseFSNotifyDrainsChannelsUntilCloseReturns(t *testing.T) {
	events := make(chan fsnotify.Event)
	errorsCh := make(chan error)
	closeDone := make(chan struct{})

	go func() {
		closeFSNotify(events, errorsCh, func() error {
			events <- fsnotify.Event{Name: "during-close"}
			errorsCh <- errors.New("during-close")
			close(events)
			close(errorsCh)
			return nil
		})
		close(closeDone)
	}()

	select {
	case <-closeDone:
	case <-time.After(time.Second):
		t.Fatal("Close did not finish after publishing shutdown event and error")
	}
}
