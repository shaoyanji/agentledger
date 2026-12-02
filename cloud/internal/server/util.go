package server

import (
	"encoding/hex"
	"net/url"
	"strconv"
)

func hexEncode(b []byte) string      { return hex.EncodeToString(b) }
func urlQueryEscape(s string) string { return url.QueryEscape(s) }
func itoa(n int) string              { return strconv.Itoa(n) }
