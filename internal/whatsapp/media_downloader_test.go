package whatsapp

import (
	"context"
	"errors"
	"testing"

	"github.com/glennprays/whatsapp-gateway/config"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

func TestNormalizeMIME(t *testing.T) {
	cases := map[string]string{
		"audio/ogg; codecs=opus":   "audio/ogg",
		"Image/JPEG":               "image/jpeg",
		"  video/mp4 ":             "video/mp4",
		"":                         "",
		"text/plain;charset=UTF-8": "text/plain",
	}
	for in, want := range cases {
		if got := normalizeMIME(in); got != want {
			t.Errorf("normalizeMIME(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGetExtensionAcceptsParameterizedMIME(t *testing.T) {
	md := &mediaDownloader{}
	ext, err := md.getExtension("audio", &waE2E.AudioMessage{Mimetype: new("audio/ogg; codecs=opus")})
	if err != nil || ext != ".ogg" {
		t.Fatalf("getExtension = %q, %v; want .ogg", ext, err)
	}
	_, err = md.getExtension("document", &waE2E.DocumentMessage{Mimetype: new("application/x-msdownload")})
	if !errors.Is(err, ErrMediaUnsupportedType) {
		t.Fatalf("err = %v, want ErrMediaUnsupportedType", err)
	}
}

// unreachableDownloader fails the test if the client lookup (the step before
// the download) is reached.
func unreachableDownloader(t *testing.T) *mediaDownloader {
	return &mediaDownloader{
		config: &config.Config{WebhookMediaDownloadEnabled: true, WebhookMediaMaxFileSizeBytes: 10 << 20},
		logger: newTestLogger(t),
		getClientFunc: func(string) *whatsmeow.Client {
			t.Fatal("download path reached; precheck must reject first")
			return nil
		},
	}
}

func TestPrecheckRejectsDeclaredOversize(t *testing.T) {
	md := unreachableDownloader(t)
	_, err := md.DownloadAndStoreMedia(context.Background(), "t", "628", &waE2E.VideoMessage{
		Mimetype: new("video/mp4"), FileLength: new(uint64(100 << 20)),
	}, "video")
	if !errors.Is(err, ErrMediaTooLarge) {
		t.Fatalf("err = %v, want ErrMediaTooLarge", err)
	}
}

func TestPrecheckRejectsUnsupportedType(t *testing.T) {
	md := unreachableDownloader(t)
	_, err := md.DownloadAndStoreMedia(context.Background(), "t", "628", &waE2E.DocumentMessage{
		Mimetype: new("application/x-msdownload"), FileLength: new(uint64(10)),
	}, "document")
	if !errors.Is(err, ErrMediaUnsupportedType) {
		t.Fatalf("err = %v, want ErrMediaUnsupportedType", err)
	}
}

func TestPrecheckZeroDeclaredSizePasses(t *testing.T) {
	if err := precheckMedia(&waE2E.ImageMessage{Mimetype: new("image/jpeg")}, 1); err != nil {
		t.Fatalf("precheck = %v, want nil for unknown size", err)
	}
	if err := precheckMedia(&waE2E.AudioMessage{Mimetype: new("audio/ogg; codecs=opus"), FileLength: new(uint64(5))}, 10); err != nil {
		t.Fatalf("precheck voice note = %v, want nil", err)
	}
}
