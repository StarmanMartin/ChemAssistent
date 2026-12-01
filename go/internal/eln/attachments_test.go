package eln

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func jsonString(s string) []byte { b, _ := json.Marshal(s); return b }

// A real PNG header is enough: nothing decodes the image.
var pngBytes = []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 40))

// test_preview_of_an_attachment_thumbnail
func TestPreviewOfAnAttachmentThumbnail(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/api/v1/attachments/thumbnail/12"] = fakeFile{body: jsonString(b64(string(pngBytes)))}
	img, err := f.source(nil).Preview(bg, PreviewAttachment, 12)
	if err != nil {
		t.Fatal(err)
	}
	if *img != (Image{Mime: "image/png", Data: b64(string(pngBytes)), Encoding: "base64"}) {
		t.Fatalf("%+v", img)
	}
	var seen []string
	for _, r := range f.log() {
		if strings.Contains(r, "attachments") {
			seen = append(seen, r)
		}
	}
	if len(seen) != 1 || seen[0] != "GET /api/v1/attachments/thumbnail/12" {
		t.Fatalf("%v", seen)
	}
}

// test_preview_falls_back_to_the_image_route
func TestPreviewFallsBackToTheImageRoute(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/api/v1/attachments/thumbnail/5"] = fakeFile{body: jsonString("")}
	f.files["/api/v1/attachments/image/5"] = fakeFile{body: pngBytes, ctype: "image/png"}
	f.files["/api/v1/attachments/image/6"] = fakeFile{body: []byte("%PDF-1.4"), ctype: "application/pdf"}
	s := f.source(nil)
	img, err := s.Preview(bg, PreviewAttachment, 5)
	if err != nil || img == nil || img.Mime != "image/png" {
		t.Fatalf("%v %+v", err, img)
	}
	// a PDF, a missing file and an unknown id are no preview
	for _, id := range []int64{6, 7} {
		img, err := s.Preview(bg, PreviewAttachment, id)
		if err != nil || img != nil {
			t.Fatalf("%d: %v %+v", id, err, img)
		}
	}
	// a thumbnail that is no JSON string also falls through
	f.files["/api/v1/attachments/thumbnail/8"] = fakeFile{body: []byte(`{"x":1}`)}
	f.files["/api/v1/attachments/image/8"] = fakeFile{body: pngBytes, ctype: "image/png"}
	if img, err := s.Preview(bg, PreviewAttachment, 8); err != nil || img == nil {
		t.Fatalf("%v %+v", err, img)
	}
}

// test_preview_size_limit and test_preview_message_names_the_real_limit
func TestPreviewSizeLimit(t *testing.T) {
	f := newFake(t, "4.0.2")
	s := f.source(nil, func(o *Options) { o.MaxPreviewBytes = 100 })
	f.files["/api/v1/attachments/thumbnail/1"] = fakeFile{body: jsonString(b64(strings.Repeat("x", 400)))}
	_, err := s.Preview(bg, PreviewAttachment, 1)
	wantError(t, err, "The preview is larger than 0 MB.")
	f.files["/api/v1/attachments/thumbnail/2"] = fakeFile{status: 404}
	f.files["/api/v1/attachments/image/2"] = fakeFile{body: []byte("x"), ctype: "image/png"}
	f.files["/api/v1/attachments/image/3"] = fakeFile{body: bytes.Repeat([]byte("x"), 500), ctype: "image/png", noLen: true}
	f.files["/api/v1/attachments/image/4"] = fakeFile{body: bytes.Repeat([]byte("x"), 500), ctype: "image/png"}
	for _, id := range []int64{3, 4} { // counted while streaming / by Content-Length
		_, err = s.Preview(bg, PreviewAttachment, id)
		wantError(t, err, "larger than")
	}
	if img, err := s.Preview(bg, PreviewAttachment, 2); err != nil || img == nil {
		t.Fatalf("%v %+v", err, img)
	}
	// the message names the real limit
	big := f.source(nil)
	f.files["/api/v1/attachments/thumbnail/9"] = fakeFile{body: jsonString(b64(strings.Repeat("x", MaxPreviewBytes+10)))}
	_, err = big.Preview(bg, PreviewAttachment, 9)
	if ex := wantError(t, err, "larger than"); ex.Msg != "The preview is larger than 5 MB." {
		t.Fatal(ex.Msg)
	}
}

// test_analysis_preview_comes_from_the_last_details
func TestAnalysisPreviewComesFromTheLastDetails(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/api/v1/attachments/thumbnail/12"] = fakeFile{body: jsonString(b64(string(pngBytes)))}
	s := f.source(nil)
	img, err := s.Preview(bg, PreviewAnalysis, 3)
	if err != nil || img != nil || f.count("GET /api/v1/attachments") != 0 || f.posts != 0 {
		t.Fatalf("not seen yet: no request, no login: %v %+v %v", err, img, f.log())
	}
	s.RememberPreviews(map[int64]int64{3: 12})
	img, err = s.Preview(bg, PreviewAnalysis, 3)
	if err != nil || img == nil || img.Mime != "image/png" || f.count("GET /api/v1/attachments/thumbnail/12") != 1 {
		t.Fatalf("%v %+v", err, img)
	}
	_, err = s.Preview(bg, "folder", 1)
	wantError(t, err, "Unknown preview kind")
}

// test_unauthorized_logs_in_again
func TestPreviewUnauthorizedLogsInAgain(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/api/v1/attachments/thumbnail/1"] = fakeFile{body: jsonString(b64(string(pngBytes)))}
	f.unauthorized = 1
	img, err := f.source(nil).Preview(bg, PreviewAttachment, 1)
	if err != nil || img == nil || f.posts != 2 {
		t.Fatalf("%v %+v %d", err, img, f.posts)
	}
}

// test_download_writes_the_file
func TestDownloadWritesTheFile(t *testing.T) {
	f := newFake(t, "4.0.2")
	content := bytes.Repeat([]byte("hello world, a file"), 10)
	f.files["/api/v1/attachments/9"] = fakeFile{body: content}
	target := filepath.Join(t.TempDir(), "deep", "er", "x.bin")
	got, err := f.source(nil).Download(bg, 9, target, NoLimit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != target || got.Size != int64(len(content)) {
		t.Fatalf("%+v", got)
	}
	data, _ := os.ReadFile(target)
	if !bytes.Equal(data, content) {
		t.Fatal("content")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(target); info.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", info.Mode())
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".*")); len(left) != 0 {
		t.Fatalf("partial file left: %v", left)
	}
	// An existing file is replaced.
	f.files["/api/v1/attachments/9"] = fakeFile{body: []byte("new")}
	if _, err := f.source(nil).Download(bg, 9, target, NoLimit); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "new" {
		t.Fatalf("%q", data)
	}
}

// test_download_over_the_limit_writes_nothing
func TestDownloadOverTheLimitWritesNothing(t *testing.T) {
	f := newFake(t, "4.0.2")
	dir := t.TempDir()
	target := filepath.Join(dir, "x.bin")
	f.files["/api/v1/attachments/9"] = fakeFile{body: bytes.Repeat([]byte("x"), 100)}
	s := f.source(nil)
	_, err := s.Download(bg, 9, target, 50)
	if ex := wantError(t, err, "100 B"); !strings.Contains(ex.Msg, "limit of 50 B") {
		t.Fatal(ex.Msg)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left: %v", entries)
	}
	// no Content-Length: counted while streaming, the partial file removed
	f.files["/api/v1/attachments/9"] = fakeFile{body: bytes.Repeat([]byte("x"), 100), noLen: true}
	_, err = s.Download(bg, 9, target, 50)
	wantError(t, err, "limit of 50 B")
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left: %v", entries)
	}
	// at the limit it works
	got, err := s.Download(bg, 9, target, 100)
	if err != nil || got.Size != 100 {
		t.Fatalf("%v %+v", err, got)
	}
}

// test_download_errors_leave_nothing
func TestDownloadErrorsLeaveNothing(t *testing.T) {
	f := newFake(t, "4.0.2")
	dir := t.TempDir()
	s := f.source(nil)
	_, err := s.Download(bg, 1, filepath.Join(dir, "a"), NoLimit) // not on the server
	wantError(t, err, "Chemotion answered the download with 404.")
	_, err = s.Download(bg, 1, "", NoLimit)
	wantError(t, err, "The download needs a target path.")
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, []byte("x"), 0o600)
	f.files["/api/v1/attachments/1"] = fakeFile{body: []byte("abc")}
	_, err = s.Download(bg, 1, filepath.Join(blocker, "sub", "x"), NoLimit) // the parent is a file
	wantError(t, err, "Could not write")
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left: %v", entries)
	}
}

// A connection that breaks off halfway removes the partial file.
func TestDownloadBrokenOffLeavesNothing(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/api/v1/attachments/2"] = fakeFile{body: bytes.Repeat([]byte("x"), 10_000)}
	dir := t.TempDir()
	target := filepath.Join(dir, "half")
	s := f.source(nil, func(o *Options) { o.DownloadTimeout = 2 * time.Second })
	f.cutAfter = 100
	_, err := s.Download(bg, 2, target, NoLimit)
	wantError(t, err, "The download broke off")
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left: %v", entries)
	}
}

// The download has its own, longer timeout: a slow body outlives the request timeout.
func TestDownloadUsesItsOwnTimeout(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.files["/api/v1/attachments/3"] = fakeFile{body: []byte("slow")}
	f.slowBody = 150 * time.Millisecond
	dir := t.TempDir()
	s := f.source(nil, func(o *Options) { o.RequestTimeout = 60 * time.Millisecond; o.DownloadTimeout = 5 * time.Second })
	if _, err := s.Download(bg, 3, filepath.Join(dir, "ok"), NoLimit); err != nil {
		t.Fatal(err)
	}
	fast := f.source(nil, func(o *Options) { o.DownloadTimeout = 40 * time.Millisecond })
	_, err := fast.Download(bg, 3, filepath.Join(dir, "late"), NoLimit)
	wantError(t, err, "Chemotion did not answer within 0.04 s.")
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left: %v", entries)
	}
}

func TestSizeText(t *testing.T) {
	for size, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.0 kB", 3400: "3.4 kB", 5_000_000: "5.0 MB", 50_000_000: "50.0 MB", 2_000_000_000: "2.0 GB", 5_000_000_000_000: "5000.0 GB"} {
		if got := SizeText(size); got != want {
			t.Errorf("%d: %q want %q", size, got, want)
		}
	}
}
