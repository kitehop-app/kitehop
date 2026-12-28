package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestCaptionSource(t *testing.T) {
	const root = "http://127.0.0.1:1234/"
	const login = root + "#token=example"
	if !captionSource(login, &application.OriginInfo{Origin: root, TopOrigin: login + "&win=1"}) {
		t.Fatal("login fragment should not change the document")
	}
	if captionSource(login, nil) {
		t.Fatal("missing origin accepted")
	}
	for _, other := range []string{"", "http://127.0.0.1:5678/", root + "other", root + "?x=1", "about:blank"} {
		if captionSource(login, &application.OriginInfo{Origin: other, TopOrigin: root}) ||
			captionSource(login, &application.OriginInfo{Origin: root, TopOrigin: other}) {
			t.Errorf("unexpected document accepted: %q", other)
		}
	}
}
