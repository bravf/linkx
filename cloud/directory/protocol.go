// Package directory defines the device enrollment protocol. The HTTPS directory
// assigns public numbers. Private keys and unsealed invitations stay on devices.
package directory

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const Lifetime = 30 * 24 * time.Hour

type Card struct {
	ID, Number, Name, Verify, Box string
}
type Command struct {
	Action                      string
	Self                        Card
	At                          int64
	Seq                         uint64
	Target, ID, Binding, Sealed string
	Ack                         []string `json:"ack,omitempty"`
	Signature                   string
}
type Item struct {
	Offer                    Command
	Created                  int64
	Status                   string
	Approval                 *Command `json:"approval,omitempty"`
	SenderDone, ReceiverDone bool
}
type Response struct {
	Number  string
	Found   *Card
	Items   []Item
	Blocked []string
	Error   string
}

var encoding = base64.RawURLEncoding

func Encode(b []byte) string { return encoding.EncodeToString(b) }
func Decode(s string, n int) []byte {
	if len(s) != encoding.EncodedLen(n) {
		return nil
	}
	b, e := encoding.Strict().DecodeString(s)
	if e != nil || len(b) != n {
		return nil
	}
	return b
}
func ValidNumber(s string) bool {
	return len(s) == 9 && s[0] != '0' && strings.Trim(s, "0123456789") == ""
}
func ValidText(s string, n int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= n && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf) && r != '\u200d' || r == '\u2028' || r == '\u2029'
	})
}
func (c Card) Valid() bool {
	return Decode(c.Verify, 32) != nil && Decode(c.Box, 32) != nil && Decode(c.ID, 24) != nil && ValidText(c.Name, 48) && strings.TrimSpace(c.Name) != "" && (c.Number == "" || ValidNumber(c.Number))
}
func (c Card) Binding() string {
	c.Name = ""
	b, _ := json.Marshal(c)
	h := sha256.Sum256(b)
	return Encode(h[:])
}
func (q Command) bytes() []byte {
	q.Signature = ""
	b, _ := json.Marshal(q)
	return append([]byte("LinkX/enrollment/1\x00"), b...)
}
func (q *Command) Sign(key ed25519.PrivateKey) { q.Signature = Encode(ed25519.Sign(key, q.bytes())) }
func (q Command) Valid() bool {
	return q.Self.Valid() && ed25519.Verify(Decode(q.Self.Verify, 32), q.bytes(), Decode(q.Signature, 64))
}
