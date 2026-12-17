package enigma

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func createAndConnectSession() (*session, *MockSocket, *RemoteObject) {
	// Setup qix session

	session := newSession(&Dialer{
		CreateSocket: func(ctx context.Context, url string, header http.Header) (Socket, error) { return NewMockSocket("") },
	})

	session.connect(context.Background(), "", nil)

	// Create rpc object
	rpcObject := session.getRemoteObject(&ObjectInterface{Handle: -1})

	return session, session.GetMockSocket(), rpcObject
}

func TestRpcInvocation(t *testing.T) {
	ctx := context.Background()

	_, testSocket, rpcObject := createAndConnectSession()

	testSocket.ExpectCall(
		`{"jsonrpc":"2.0","delta":false,"method":"DummyQixMethod","handle":-1,"id":1,"params":["a","b"]}`,
		`{"handle": -1, "id": 1, "result": "resultstring"}`)

	// Invoke rpc Method
	resultHolder := ""
	rpcerr := rpcObject.RPC(ctx, "DummyQixMethod", &resultHolder, "a", "b")

	// Expected response should be received
	assert.Equal(t, resultHolder, "resultstring")
	assert.Nil(t, rpcerr)

}

func TestRpcInvocationWithChangeListContext(t *testing.T) {
	cl := ChangeLists{}
	ctx := context.WithValue(context.Background(), ChangeListsKey{}, &cl)

	_, testSocket, rpcObject := createAndConnectSession()

	testSocket.ExpectCall(
		`{"jsonrpc":"2.0","delta":false,"method":"DummyQixMethod","handle":-1,"id":1,"params":["a","b"]}`,
		`{"handle": -1, "id": 1, "result": "resultstring","change":[1,7,8,9,10,11,12,13,14,15,16,17],"close":[5,6]}`)

	// Invoke rpc Method
	resultHolder := ""
	rpcerr := rpcObject.RPC(ctx, "DummyQixMethod", &resultHolder, "a", "b")

	// Expected response should be received
	assert.Equal(t, "resultstring", resultHolder)
	assert.Nil(t, rpcerr)

	expectedChanges := []int{1, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17}
	assert.Equal(t, expectedChanges, cl.Changed)

	expectedCloses := []int{5, 6}
	assert.Equal(t, expectedCloses, cl.Closed)

}

func TestClose(t *testing.T) {
	session, testSocket, _ := createAndConnectSession()
	// Close socket and wait for suspend event
	testSocket.Close()
	<-session.Disconnected()
}

func TestRawArrayConversion(t *testing.T) {
	p1 := json.RawMessage("string1")
	p2 := json.RawMessage("string2")
	params := []interface{}{p1, p2}
	result := convertToRawSliceIfNeeded(params)
	assert.Equal(t, "[]jsontext.Value", reflect.TypeOf(result).String())
}
func TestRawArrayConversionWithoutRawContent(t *testing.T) {
	p1 := "string1"
	p2 := "string2"
	params := []interface{}{p1, p2}
	result := convertToRawSliceIfNeeded(params)
	assert.Equal(t, params, result, "Should not convert the slice")
}

func TestRpcInvocationNilResult(t *testing.T) {
	_, testSocket, rpcObject := createAndConnectSession()

	testSocket.ExpectCall(
		`{"jsonrpc":"2.0","delta":false,"method":"DummyQixMethod","handle":-1,"id":1,"params":[]}`,
		`{"handle": -1, "id": 1, "result": null}`)

	resultHolder := ""
	assert.NotPanics(t, func() {
		assert.ErrorContains(t, rpcObject.RPC(context.Background(), "DummyQixMethod", &resultHolder), `"result": null`)
	})
}

type closingSocket struct {
	closeOnce sync.Once
	closed    chan struct{}
}

func newClosingSocket() *closingSocket {
	return &closingSocket{closed: make(chan struct{})}
}

func (s *closingSocket) WriteMessage(int, []byte) error {
	select {
	case <-s.closed:
		return context.Canceled
	default:
		return nil
	}
}

func (s *closingSocket) ReadMessage() (int, []byte, error) {
	<-s.closed
	return 0, nil, context.Canceled
}

func (s *closingSocket) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func TestRpcInvocationDuringDisconnectDoesNotHang(t *testing.T) {
	const workers = 100
	for attempt := 0; attempt < 10; attempt++ {
		session := newSession(&Dialer{
			CreateSocket: func(ctx context.Context, url string, header http.Header) (Socket, error) {
				return newClosingSocket(), nil
			},
		})
		_ = session.connect(context.Background(), "", nil)
		rpcObject := session.getRemoteObject(&ObjectInterface{Handle: -1})

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				<-start
				_ = rpcObject.RPC(context.Background(), "DummyQixMethod", nil)
			}()
		}

		close(start)
		session.DisconnectFromServer()

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("attempt %d: RPC calls hung after DisconnectFromServer (pendingCallCount=%d)", attempt, session.pendingCallCount())
		}
		assert.Equal(t, 0, session.pendingCallCount())
	}
}

func TestSendCancelRequestDoesNotLeakAfterDisconnect(t *testing.T) {
	session, _, _ := createAndConnectSession()
	session.DisconnectFromServer()

	// Fill outgoingMessages to simulate a full buffer after the writer has exited
	for len(session.outgoingMessages) < cap(session.outgoingMessages) {
		session.outgoingMessages <- []byte(`{}`)
	}

	before := runtime.NumGoroutine()
	const cancels = 10
	for i := 0; i < cancels; i++ {
		session.sendCancelRequest(i + 1)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("sendCancelRequest leaked goroutines after disconnect: before=%d after=%d", before, runtime.NumGoroutine())
}
