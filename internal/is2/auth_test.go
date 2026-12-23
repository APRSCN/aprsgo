package is2

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"google.golang.org/protobuf/proto"
)

func TestPeerAuthenticationAndKeyChange(t *testing.T) {
	now := time.Unix(1730000000, 0)
	tx := Keys{ByID: map[int]string{1: "previous", 2: "current"}, Transmit: 2}
	rx := Keys{ByID: tx.ByID, Transmit: 1}
	msg := Ping(pb.IS2KeepalivePing_REQUEST, 19, []byte("opaque"))
	data, err := tx.Sign(msg, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []int{-11, -10, 0, 10, 11} {
		got, err := rx.Verify(data, now.Add(time.Duration(d)*time.Second))
		if d < -10 || d > 10 {
			if !errors.Is(err, ErrTime) {
				t.Fatalf("accepted offset %d: %v", d, err)
			}
		} else if err != nil || !proto.Equal(got, msg) {
			t.Fatalf("offset %d: %v", d, err)
		}
	}
	for _, offset := range []int{4, len(data) - 33, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[offset] ^= 1
		if _, err = rx.Verify(bad, now); !errors.Is(err, ErrSignature) {
			t.Fatalf("unexpected signature result for byte %d: %v", offset, err)
		}
	}
	removed := Keys{ByID: map[int]string{1: "previous"}, Transmit: 1}
	if _, err := removed.Verify(data, now); !errors.Is(err, ErrSignature) {
		t.Fatal("accepted removed key")
	}
	if _, err := (Keys{}).Verify(data, now); !errors.Is(err, ErrMissingKey) {
		t.Fatal(err)
	}
	if _, err := rx.Verify(data[:len(data)-1], now); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
	if _, err := tx.Sign(Ping(pb.IS2KeepalivePing_REQUEST, 1, make([]byte, MaxDatagram)), now); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
}

func TestSignedControlIdentityAndExtensions(t *testing.T) {
	now := time.Unix(1730000000, 0)
	keys := Keys{ByID: map[int]string{0: "shared test key"}}
	for _, kind := range []string{"hello", "ok"} {
		line, err := keys.Line(kind, "T2LOCAL", "APRSGo/test", "token1", now)
		if err != nil {
			t.Fatal(err)
		}
		c, err := keys.ParseControl(string(line), "T2LOCAL", now)
		if err != nil || c.Kind != kind || c.Token != "token1" || c.Software != "APRSGo/test" {
			t.Fatalf("%+v %v", c, err)
		}
		if _, err := keys.ParseControl(string(line)+"\r\n", "T2LOCAL", now); err != nil {
			t.Fatalf("CRLF on control datagram: %v", err)
		}
		if _, err := keys.ParseControl(string(line)+"\r\n\r\n", "T2LOCAL", now); !errors.Is(err, ErrControl) {
			t.Fatalf("accepted multiple lines: %v", err)
		}
		for _, test := range []struct {
			text, id string
			at       time.Time
			want     error
		}{
			{string(line), "OTHER", now, ErrControl},
			{string(line), "T2LOCAL", now.Add(11 * time.Second), ErrTime},
			{string(line) + " k=1", "T2LOCAL", now, ErrControl},
			{strings.Replace(string(line), "token1", "token2", 1), "T2LOCAL", now, ErrSignature},
			{strings.Replace(string(line), " v=", " v=2 v=", 1), "T2LOCAL", now, ErrControl},
		} {
			_, err := keys.ParseControl(test.text, test.id, test.at)
			if !errors.Is(err, test.want) || strings.Contains(err.Error(), keys.ByID[0]) {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	}
	if _, err := keys.Line("ok", "T2LOCAL", "bad\nvalue", "token", now); !errors.Is(err, ErrControl) {
		t.Fatal(err)
	}
}
