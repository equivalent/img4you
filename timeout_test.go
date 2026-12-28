package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An upload whose body stops arriving is cut off with 408 once
// uploadReadTimeout passes, so it cannot hold its disk reservation forever.
func TestSlowUploadTimesOut(t *testing.T) {
	old := uploadReadTimeout
	uploadReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { uploadReadTimeout = old })

	_, handler := newTestApp(t)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Promise a 1 MB body, send only the start of it, then stall.
	fmt.Fprintf(conn, "POST /images HTTP/1.1\r\nHost: x\r\nAccept: application/json\r\n"+
		"Content-Type: multipart/form-data; boundary=B\r\nContent-Length: 1048576\r\n\r\n"+
		"--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG")

	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("status = %d, want 408", resp.StatusCode)
	}
}
