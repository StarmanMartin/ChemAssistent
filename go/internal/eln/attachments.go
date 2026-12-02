package eln

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// PreviewKind says what Preview's id is.
const (
	PreviewAnalysis   = "analysis"   // the preview attachment of an analysis (see RememberPreviews)
	PreviewAttachment = "attachment" // the thumbnail of one attachment
)

// Preview is the preview image of an analysis (kind "analysis": its preview
// attachment from the last RememberPreviews) or the thumbnail of an attachment
// (kind "attachment"), loaded as the web client does (GET
// /api/v1/attachments/thumbnail/<id>, a base64 PNG; without one GET
// .../image/<id>, e.g. an image the server made no thumbnail of). nil when there
// is none; one over the preview limit is an *Error.
func (s *Source) Preview(ctx context.Context, kind string, id int64) (*Image, error) {
	if kind != PreviewAnalysis && kind != PreviewAttachment {
		return nil, errf("Unknown preview kind %q.", kind)
	}
	attachment := id
	if kind == PreviewAnalysis {
		s.previewMu.Lock()
		found, ok := s.previews[id]
		s.previewMu.Unlock()
		if !ok {
			return nil, nil
		}
		attachment = found
	}
	limit := int64(s.opt.MaxPreviewBytes)
	tooLarge := errf("The preview is larger than %d MB.", limit/1_000_000)
	return call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) (*Image, error) {
		cli := sess.cli
		thumb, big, err := cli.thumbnail(ctx, attachment, limit)
		if err != nil {
			return nil, err
		}
		if big || int64(len(thumb))/4*3 > limit+3 {
			return nil, tooLarge
		}
		if thumb != "" {
			data, err := base64.StdEncoding.DecodeString(thumb)
			if err != nil {
				return nil, fmt.Errorf("the thumbnail of attachment %d is not base64: %w", attachment, err)
			}
			image, err := ImageOf("thumbnail.png", data, "")
			return &image, err
		}
		resp2, err := cli.do(ctx, fmt.Sprintf("/api/v1/attachments/image/%d", attachment), nil)
		if err != nil {
			return nil, err
		}
		defer resp2.Body.Close()
		switch {
		case resp2.StatusCode == http.StatusUnauthorized:
			return nil, &unauthorizedError{"401"}
		case resp2.StatusCode != http.StatusOK:
			return nil, nil
		case resp2.ContentLength > limit:
			return nil, tooLarge
		}
		content, big, err := readLimited(resp2.Body, limit) // no Content-Length: counted
		if err != nil {
			return nil, &ConnectError{fmt.Sprintf("The preview broke off: %v", err)}
		}
		if big {
			return nil, tooLarge
		}
		image, err := ImageOf("image", content, resp2.Header.Get("Content-Type"))
		if err != nil { // a PDF or another type the panel cannot show
			return nil, nil
		}
		return &image, nil
	})
}

// thumbnail is the base64 string GET /api/v1/attachments/thumbnail/<id> answers,
// "" when there is none (a missing file, an answer that is no JSON string); big
// when the answer is far over the limit. A 401 is an unauthorized error.
func (c *Client) thumbnail(ctx context.Context, attachment, limit int64) (encoded string, big bool, err error) {
	resp, err := c.do(ctx, fmt.Sprintf("/api/v1/attachments/thumbnail/%d", attachment), nil)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return "", false, &unauthorizedError{"401"}
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, nil
	}
	body, big, err := readLimited(resp.Body, limit*4/3+4096)
	if err != nil {
		return "", false, &ConnectError{fmt.Sprintf("The preview broke off: %v", err)}
	}
	if big {
		return "", true, nil
	}
	if json.Unmarshal(body, &encoded) != nil {
		return "", false, nil
	}
	return encoded, false, nil
}

// DownloadResult is the answer of Download.
type DownloadResult struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// NoLimit is Download's maxBytes for "no limit".
const NoLimit int64 = -1

// Download streams an attachment (GET /api/v1/attachments/<id>) to path (missing
// folders are created, the file is 0600). A file larger than maxBytes (NoLimit:
// none) is an *Error naming its size, and nothing is written; a partial file is
// removed on any error. The data goes to the dotfile ".<name>.part" next to the
// target first (JupyterBridge.sync_up skips dotfiles, so a half-written download
// in the exchange folder never goes to JupyterLab) and is renamed when complete.
// It has its own, longer timeout.
func (s *Source) Download(ctx context.Context, attachmentID int64, target string, maxBytes int64) (*DownloadResult, error) {
	if target == "" {
		return nil, errf("The download needs a target path.")
	}
	over := func(size int64) *Error {
		limit := maxBytes
		if limit < 0 {
			limit = 0
		}
		return errf("The file is %s, over the limit of %s.", SizeText(size), SizeText(limit))
	}
	return call(s, ctx, s.opt.DownloadTimeout, func(ctx context.Context, sess *session, _ config.Config) (*DownloadResult, error) {
		resp, err := sess.cli.do(ctx, fmt.Sprintf("/api/v1/attachments/%d", attachmentID), nil)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			return nil, &unauthorizedError{"401"}
		case resp.StatusCode != http.StatusOK:
			return nil, errf("Chemotion answered the download with %d.", resp.StatusCode)
		case maxBytes >= 0 && resp.ContentLength > maxBytes:
			return nil, over(resp.ContentLength)
		}
		abs, err := filepath.Abs(target)
		if err != nil {
			abs = target
		}
		folder, name := filepath.Split(abs)
		partial := filepath.Join(folder, "."+name+".part")
		defer os.Remove(partial) // a no-op after the rename
		size, err := writePrivate(partial, folder, resp.Body, maxBytes, over)
		if err != nil {
			var ex *Error
			if errors.As(err, &ex) {
				return nil, err
			}
			var broke *brokeOff
			if errors.As(err, &broke) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errf("The download broke off: %v", broke.err)
			}
			return nil, errf("Could not write %s: %v", target, err)
		}
		if err := paths.Replace(partial, target); err != nil {
			return nil, errf("Could not write %s: %v", target, err)
		}
		return &DownloadResult{Path: target, Size: size}, nil
	})
}

// brokeOff marks a failure while reading the answer (not while writing the file).
type brokeOff struct{ err error }

func (e *brokeOff) Error() string { return e.err.Error() }

// writePrivate creates the folder (0700) and the file (0600) and copies the body into it.
func writePrivate(file, folder string, body io.Reader, maxBytes int64, over func(int64) *Error) (int64, error) {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	var size int64
	buf := make([]byte, 1<<20)
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			size += int64(n)
			if maxBytes >= 0 && size > maxBytes {
				out.Close()
				return 0, over(size)
			}
			if _, err := out.Write(buf[:n]); err != nil {
				out.Close()
				return 0, err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			out.Close()
			return 0, &brokeOff{readErr}
		}
	}
	return size, out.Close()
}
