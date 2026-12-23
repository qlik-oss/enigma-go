package enigma

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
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

type writeFailSocket struct {
	writeErr  error
	closeOnce sync.Once
	closed    chan struct{}
}

func (s *writeFailSocket) WriteMessage(int, []byte) error {
	return s.writeErr
}

func (s *writeFailSocket) ReadMessage() (int, []byte, error) {
	<-s.closed
	return 0, nil, errors.New("socket closed")
}

func (s *writeFailSocket) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func TestWriteErrorUnblocksReaderAndFailsPendingRPC(t *testing.T) {
	writeErr := errors.New("write failed")
	sock := &writeFailSocket{writeErr: writeErr, closed: make(chan struct{})}
	session := newSession(&Dialer{
		CreateSocket: func(ctx context.Context, url string, header http.Header) (Socket, error) {
			return sock, nil
		},
	})
	_ = session.connect(context.Background(), "", nil)
	rpcObject := session.getRemoteObject(&ObjectInterface{Handle: -1})

	errCh := make(chan error, 1)
	go func() {
		errCh <- rpcObject.RPC(context.Background(), "DummyQixMethod", nil)
	}()

	select {
	case err := <-errCh:
		assert.ErrorIs(t, err, writeErr)
	case <-time.After(time.Second):
		_ = sock.Close()
		t.Fatal("RPC hung after WriteMessage failed")
	}

	select {
	case <-session.Disconnected():
	case <-time.After(time.Second):
		_ = sock.Close()
		t.Fatal("session did not disconnect after WriteMessage failed")
	}
	assert.Equal(t, 0, session.pendingCallCount())
}
