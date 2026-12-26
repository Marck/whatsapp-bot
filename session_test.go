package main

import (
	"bytes"
	"io"
	"log/slog"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
)

func TestLinkShowsQRCode(t *testing.T) {
	codes := make(chan whatsmeow.QRChannelItem, 2)
	codes <- whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "invented code"}
	codes <- whatsmeow.QRChannelSuccess
	var out bytes.Buffer
	if err := link(t.Context(), nil, codes, "", &out, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	_, qr, ok := strings.Cut(strings.TrimSpace(out.String()), "\n")
	if !ok || !strings.ContainsAny(qr, "▀▄") {
		t.Fatalf("no QR code in the output:\n%s", out.String())
	}
	// Phones need a light border around the code. The top line is only border.
	border, _, _ := strings.Cut(qr, "\n")
	if strings.Trim(border, border[:len("█")]) != "" {
		t.Errorf("no border above the QR code: %q", border)
	}
}

func TestLinkReportsFailure(t *testing.T) {
	for _, item := range []whatsmeow.QRChannelItem{
		whatsmeow.QRChannelTimeout,
		whatsmeow.QRChannelClientOutdated,
		{Event: whatsmeow.QRChannelEventError, Error: io.ErrUnexpectedEOF},
	} {
		codes := make(chan whatsmeow.QRChannelItem, 1)
		codes <- item
		if err := link(t.Context(), nil, codes, "", io.Discard, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
			t.Errorf("%s gave no error", item.Event)
		}
	}
}
