package enigma

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSessionEvents(t *testing.T) {

	s := newSessionEvents()
	messageChannel1 := s.SessionMessageChannel("OnConnected")
	s.emitSessionMessage("OnConnected", json.RawMessage(`{"data": "data"}`))
	messageChannel2 := s.SessionMessageChannel("OnConnected")

	data1 := <-messageChannel1
	data2 := <-messageChannel2
	assert.Equal(t, `{"data": "data"}`, string(data1.Content))
	assert.Equal(t, `{"data": "data"}`, string(data2.Content))
}

func TestEmitSessionMessageDoesNotBlockOnFullChannel(t *testing.T) {
	s := newSessionEvents()
	allCh := s.SessionMessageChannel()
	filteredCh := s.SessionMessageChannel("OnConnected")

	done := make(chan struct{})
	go func() {
		for i := 0; i < cap(allCh)+10; i++ {
			s.emitSessionMessage("OnConnected", json.RawMessage(`{}`))
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("emitSessionMessage blocked on a full channel")
	}

	assert.Len(t, allCh, cap(allCh))
	assert.Len(t, filteredCh, cap(filteredCh))
	s.CloseSessionMessageChannel(allCh)
	s.CloseSessionMessageChannel(filteredCh)
	assert.Empty(t, s.channels)
}
