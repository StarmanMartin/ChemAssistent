package eln

import "encoding/base64"

func decodeURLBase64(s string) ([]byte, error) { return base64.URLEncoding.DecodeString(s) }
