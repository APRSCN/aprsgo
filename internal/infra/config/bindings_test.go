package config

import (
	"strings"
	"testing"
)

func TestValidatePortOwnership(t *testing.T) {
	for name, suffix := range map[string]string{
		"status on data":       "Listen a igate tcp 0.0.0.0 14580\nHTTPStatus 127.0.0.1 14580",
		"two HTTP roles":       "HTTPStatus 127.0.0.1 14501\nHTTPUpload [::ffff:127.0.0.1] 14501",
		"expanded IPv6":        "Listen a igate tcp ::1 14580\nListen b fullfeed tcp [0:0:0:0:0:0:0:1] 14580",
		"dual-stack":           "Listen a igate tcp :: 14580\nListen b fullfeed tcp 127.0.0.1 14580",
		"peer on UDP feed":     "Listen a igate udp :: 14580\nPeerGroup local udp 127.0.0.1:14580 OTHER 127.0.0.1:14582",
		"two peers one remote": "PeerGroup local udp 127.0.0.1:14580 OTHER 127.0.0.1:14582 SECOND [::ffff:127.0.0.1]:14582",
		"ambiguous peer":       "PeerGroup local udp 127.0.0.1:14580 OTHER 127.0.0.1:14582 other 127.0.0.1:14583",
		"invalid address":      "Uplink test full tcp invalid:host 10152",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadDirectives(strings.NewReader(header + suffix)); err == nil {
				t.Fatal("invalid binding accepted")
			}
		})
	}
	for _, suffix := range []string{
		"Listen a igate tcp 0.0.0.0 14580\nListen b igate udp 0.0.0.0 14580",
		"Listen a igate tcp 0.0.0.0 14580\nListen b igate tcp ::1 14580",
		"Listen a igate tcp 127.0.0.1 14580\nListen b igate tcp 127.0.0.2 14580",
		"Listen a igate tcp 127.0.0.1 14580\nPeerGroup local udp 127.0.0.1:14580 OTHER 127.0.0.1:14582",
	} {
		if _, err := ReadDirectives(strings.NewReader(header + suffix)); err != nil {
			t.Error(err)
		}
	}
}

func TestDirectiveStatusOptions(t *testing.T) {
	for _, v := range []string{"ShowEmail=1", "ShowEmail=0", "ShowEmail", "showemail=0"} {
		c, err := ReadDirectives(strings.NewReader(header + "HTTPStatusOptions " + v))
		if err != nil || c.Server.ShowEmail == strings.HasSuffix(v, "=0") {
			t.Errorf("%s failed: %v", v, err)
		}
	}
}
