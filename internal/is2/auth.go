package is2

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
)

const (
	// ControlPrefix distinguishes IS2 peer negotiation from text APRS packets.
	ControlPrefix = "#is2 peer "
	// MaxDatagram limits a signed UDP frame including its trailer.
	MaxDatagram = 1400
	trailer     = 6 + sha256.Size
	marker      = 5
	tolerance   = 10
)

var (
	// ErrMissingKey indicates that peer authentication is not configured.
	ErrMissingKey = errors.New("control packet ignored, no PeerGroupKey")
	// ErrSignature marks a failed authentication check.
	ErrSignature = errors.New("invalid IS2 signature")
	// ErrTime marks a datagram outside the permitted clock window.
	ErrTime = errors.New("IS2 timestamp outside acceptance window")
	// ErrControl marks an invalid negotiation line.
	ErrControl = errors.New("invalid IS2 control packet")
)

// Keys is a read-only snapshot. Receive keys can overlap during rotation.
type Keys struct {
	ByID     map[int]string
	Transmit int
}

// Enabled reports whether a transmit key is present.
func (k Keys) Enabled() bool { return k.ByID[k.Transmit] != "" }

func mac(key string, data []byte) []byte {
	h := hmac.New(sha256.New, []byte(key))
	_, _ = h.Write(data)
	return h.Sum(nil)
}

// Sign produces a complete signed datagram. The timestamp, marker, key index
// and the whole frame are authenticated together.
func (k Keys) Sign(m *pb.IS2Message, now time.Time) ([]byte, error) {
	if !k.Enabled() {
		return nil, ErrMissingKey
	}
	frame, err := Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(frame)+trailer > MaxDatagram {
		return nil, ErrFrame
	}
	d := append(frame, marker, byte(k.Transmit))
	d = binary.BigEndian.AppendUint32(d, uint32(now.Unix()))
	return append(d, mac(k.ByID[k.Transmit], d)...), nil
}

// Verify authenticates the datagram and checks its age before deserialisation.
func (k Keys) Verify(data []byte, now time.Time) (*pb.IS2Message, error) {
	if !k.Enabled() {
		return nil, ErrMissingKey
	}
	if len(data) < trailer+overhead+minBody || len(data) > MaxDatagram {
		return nil, ErrFrame
	}
	end := len(data) - trailer
	if data[end] != marker || int(binary.BigEndian.Uint16(data[2:]))+overhead != end {
		return nil, ErrFrame
	}
	key := k.ByID[int(data[end+1])]
	if key == "" || !hmac.Equal(mac(key, data[:end+6]), data[end+6:]) {
		return nil, ErrSignature
	}
	ts := int64(binary.BigEndian.Uint32(data[end+2:]))
	if delta := now.Unix() - ts; delta < -tolerance || delta > tolerance {
		return nil, ErrTime
	}
	return Read(bytes.NewReader(data[:end]))
}

// Control contains only the authenticated fields needed for negotiation.
type Control struct {
	Kind, Version, Software, Token string
}

// Line signs an outgoing version 2 proposal or acknowledgement.
func (k Keys) Line(kind, id, software, token string, now time.Time) ([]byte, error) {
	if !k.Enabled() {
		return nil, ErrMissingKey
	}
	if (kind != "hello" && kind != "ok") || !validID(id) || !word(software, 128) || !word(token, 64) {
		return nil, ErrControl
	}
	body := fmt.Sprintf("%s%s v=2 id=%s vers=%s token=%s key=%d ts=%d", ControlPrefix, kind, id, software, token, k.Transmit, now.Unix())
	return []byte(body + " mac=" + hex.EncodeToString(mac(k.ByID[k.Transmit], []byte(body)))), nil
}

func word(v string, maxLength int) bool {
	if len(v) == 0 || len(v) > maxLength {
		return false
	}
	for i := range len(v) {
		if v[i] < 33 || v[i] > 126 {
			return false
		}
	}
	return true
}

// ParseControl accepts extension fields, requires unambiguous signed values
// for all mandatory keys, and never includes key material in diagnostics.
func (k Keys) ParseControl(line, peer string, now time.Time) (Control, error) {
	var c Control
	if !k.Enabled() {
		return c, ErrMissingKey
	}
	// A trailing CRLF on a UDP control line follows the signature and
	// lies outside the authenticated body
	line = strings.TrimSuffix(line, "\r\n")
	if !strings.HasPrefix(line, ControlPrefix) || len(line) > MaxDatagram || strings.ContainsAny(line, "\r\n\x00") {
		return c, ErrControl
	}
	body, signature, ok := strings.Cut(line, " mac=")
	if !ok || len(signature) != sha256.Size*2 {
		return c, fmt.Errorf("%w: without a signature at the end", ErrControl)
	}
	fields := strings.Fields(body[len(ControlPrefix):])
	if len(fields) == 0 {
		return c, ErrControl
	}
	kv := make(map[string]string, 6)
	for _, f := range fields[1:] {
		name, value, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		switch name {
		case "key", "v", "id", "token", "ts", "vers":
			if _, present := kv[name]; present {
				return c, ErrControl
			}
			kv[name] = value
		}
	}
	id, err := strconv.ParseUint(kv["key"], 10, 4)
	if err != nil {
		return c, ErrControl
	}
	key := k.ByID[int(id)]
	if key == "" {
		return c, fmt.Errorf("%w: signed with undefined key ID %d", ErrSignature, id)
	}
	got, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(mac(key, []byte(body)), got) {
		return c, fmt.Errorf("%w: control packet with wrong signature", ErrSignature)
	}
	ts, err := strconv.ParseUint(kv["ts"], 10, 32)
	if err != nil {
		return c, ErrControl
	}
	if d := now.Unix() - int64(ts); d < -tolerance || d > tolerance {
		return c, fmt.Errorf("%w: control packet timestamp is off by %d seconds", ErrTime, d)
	}
	if kv["id"] == "" || kv["v"] == "" || !word(kv["token"], 64) {
		return c, fmt.Errorf("%w: v, id or token missing", ErrControl)
	}
	if !strings.EqualFold(kv["id"], peer) {
		return c, fmt.Errorf("%w: peer ID mismatch", ErrControl)
	}
	if v := kv["vers"]; v != "" && !word(v, 128) {
		return c, ErrControl
	}
	c = Control{Kind: fields[0], Version: kv["v"], Software: kv["vers"], Token: kv["token"]}
	switch c.Kind {
	case "hello":
		found := false
		for _, v := range strings.Split(c.Version, ",") {
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil || n == 0 {
				found = false
				break
			}
			found = found || n == 2
		}
		if !found {
			return Control{}, fmt.Errorf("%w: offered versions, none of which are supported", ErrControl)
		}
	case "ok":
		if c.Version != "2" {
			return Control{}, fmt.Errorf("%w: 'ok' packet: invalid version", ErrControl)
		}
	default:
		return Control{}, ErrControl
	}
	return c, nil
}
