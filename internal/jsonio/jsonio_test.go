package jsonio

import (
	"bytes"
	"testing"
)

func TestWriteErrorEnvelope(t *testing.T) {
	var b bytes.Buffer
	WriteError(&b, "not_found", "no such observation")
	if b.String() != `{"ok":false,"error":{"code":"not_found","message":"no such observation"}}`+"\n" {
		t.Fatal(b.String())
	}
}

func TestWriteEnvelope(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, map[string]string{"id": "obs_1"}); err != nil {
		t.Fatal(err)
	}
	if want := `{"ok":true,"data":{"id":"obs_1"}}` + "\n"; b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
}

func TestWriteDoesNotEscapeHTML(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, "<a>&"); err != nil {
		t.Fatal(err)
	}
	if want := `{"ok":true,"data":"<a>&"}` + "\n"; b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
}

func TestWriteList(t *testing.T) {
	var b bytes.Buffer
	if err := WriteList(&b, []string{"a", "b"}, 2, 10, 0); err != nil {
		t.Fatal(err)
	}
	if want := `{"ok":true,"data":{"items":["a","b"],"total":2,"limit":10,"offset":0}}` + "\n"; b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
}

func TestWriteListEmpty(t *testing.T) {
	var b bytes.Buffer
	if err := WriteList[string](&b, nil, 0, 10, 0); err != nil {
		t.Fatal(err)
	}
	if want := `{"ok":true,"data":{"items":[],"total":0,"limit":10,"offset":0}}` + "\n"; b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
}
