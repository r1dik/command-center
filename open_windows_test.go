package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Windows takes the address and its default browser asks for the page.
func TestOpenPage(t *testing.T) {
	asked := make(chan string, 20)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case asked <- r.UserAgent():
		default:
		}
	}))
	defer s.Close()
	if err := openPage(s.URL + "/#this-week"); err != nil {
		t.Fatal(err)
	}
	select {
	case who := <-asked:
		t.Log("opened by", who)
	case <-time.After(30 * time.Second):
		t.Error("no browser asked for the page")
	}
}
