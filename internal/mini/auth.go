package mini

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const initDataHeader = "X-Telegram-Init-Data"

func deriveKey(token string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, []byte("WebAppData"))
	mac.Write([]byte(token))
	var key [sha256.Size]byte
	mac.Sum(key[:0])
	return key
}

func (s *Server) authorize(raw string, now time.Time) (time.Time, bool) {
	fields, ok := parseInitData(raw)
	if !ok {
		return time.Time{}, false
	}
	hash, err := hex.DecodeString(fields["hash"])
	if err != nil || len(hash) != sha256.Size {
		return time.Time{}, false
	}
	delete(fields, "hash")
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	rows := make([]string, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, key+"="+fields[key])
	}
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write([]byte(strings.Join(rows, "\n")))
	if !hmac.Equal(hash, mac.Sum(nil)) {
		return time.Time{}, false
	}

	// Compare Unix seconds before converting any untrusted value to time.Time.
	stamp, err := strconv.ParseInt(fields["auth_date"], 10, 64)
	if err != nil || stamp < now.Add(-s.maxAge).Unix() || stamp > now.Add(time.Minute).Unix() {
		return time.Time{}, false
	}
	// auth_date has second precision, but the expiry cutoff can be fractional.
	issued := time.Unix(stamp, 0)
	if now.Sub(issued) > s.maxAge || !operatorID(fields["user"], s.userID) {
		return time.Time{}, false
	}
	return issued.Add(s.maxAge), true
}

func parseInitData(raw string) (map[string]string, bool) {
	if raw == "" || len(raw) > 8192 || !initDataText(raw) {
		return nil, false
	}
	fields := make(map[string]string)
	for pair := range strings.SplitSeq(raw, "&") {
		k, v, found := strings.Cut(pair, "=")
		key, keyErr := url.QueryUnescape(k)
		value, valueErr := url.QueryUnescape(v)
		// Keep the signed key=value and newline delimiters unambiguous.
		if !found || keyErr != nil || valueErr != nil || key == "" || strings.Contains(key, "=") ||
			!initDataText(key) || !initDataText(value) {
			return nil, false
		}
		if _, duplicate := fields[key]; duplicate {
			return nil, false
		}
		fields[key] = value
	}
	return fields, true
}

func initDataText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

func operatorID(raw string, allowed int64) bool {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var user map[string]any
	if err := dec.Decode(&user); err != nil || dec.Decode(new(any)) != io.EOF {
		return false
	}
	number, ok := user["id"].(json.Number)
	if !ok {
		return false
	}
	id, err := number.Int64()
	return err == nil && id > 0 && id == allowed
}
