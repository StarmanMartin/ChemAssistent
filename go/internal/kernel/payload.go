package kernel

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
)

func base64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// docsPayload is what _ca_apiref reads: base64(zlib(JSON {name: text})).
func docsPayload(docs map[string]string) (string, error) {
	raw, err := json.Marshal(docs)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64Std(buf.Bytes()), nil
}
