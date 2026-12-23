package handler

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime"
	"net/netip"
	"strings"

	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/gofiber/fiber/v3"
)

// maxSubmitBody bounds the size of an HTTP submit POST body.
const maxSubmitBody = 4096

// Submit handles APRS-IS HTTP packet upload (POST).
//
// The request body must be:
//
//	user CALL pass CODE vers SW VER\r\n
//	PACKET\r\n
//
// with Content-Type "application/octet-stream". Regional uploads also
// accept gzip, subject to the same limit on encoded and decoded bytes
func Submit(c fiber.Ctx) error {
	ctype, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
	if err != nil || ctype != "application/octet-stream" {
		return c.Status(fiber.StatusBadRequest).SendString("wrong or missing content-type\n")
	}

	body := c.BodyRaw()
	if len(body) == 0 {
		return c.Status(fiber.StatusBadRequest).SendString("empty body\n")
	}
	if len(body) > maxSubmitBody {
		return c.Status(fiber.StatusBadRequest).SendString("body too large\n")
	}

	if enc := c.Get(fiber.HeaderContentEncoding); enc != "" && !strings.EqualFold(enc, "identity") {
		if !strings.EqualFold(enc, "gzip") || !security.Snapshot().Regional() {
			return c.Status(fiber.StatusUnsupportedMediaType).SendString("unsupported content-encoding\n")
		}
		body, err = readUploadGzip(body)
		if err != nil || len(body) == 0 || len(body) > maxSubmitBody {
			return c.Status(fiber.StatusBadRequest).SendString("invalid compressed envelope\n")
		}
	}

	addr, _ := netip.ParseAddr(c.IP())
	res, err := listener.SubmitFrom(string(body), listener.SubmitHTTP, addr)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).SendString(err.Error() + "\n")
	}
	if res.Accepted == 0 {
		if res.Overloaded > 0 {
			return c.Status(fiber.StatusServiceUnavailable).SendString("packet capacity exceeded\n")
		}
		// Envelope was valid but every packet was rejected (parse/loop/dup).
		return c.Status(fiber.StatusBadRequest).SendString("packet parsing failure\n")
	}

	return c.Status(fiber.StatusOK).SendString("ok\n")
}

// Read through the checksum before publishing any packet. Stop at the
// first byte over the limit, including across concatenated gzip members
func readUploadGzip(body []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, maxSubmitBody+1))
}
