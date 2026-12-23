package listener

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsutils/parser"
)

// handleServerMessage runs under c.mu. Commands belong only to the submitting
// session's own source; relayed and nested messages cannot alter its filter.
func (c *clientSession) handleServerMessage(p parser.Parsed) {
	if !c.loggedIn || p.SubPacket != nil || !strings.EqualFold(p.From, c.callSign) || p.Response != "" {
		return
	}
	prefix := fmt.Sprintf("SERVER>APRS,TCPIP*,qAZ,%s::%-9s:", config.ServerID(), c.callSign)
	if p.MsgNo != "" {
		if err := c.Send(prefix + "ack" + p.MsgNo); err != nil {
			return
		}
	}
	reply := "Unknown command"
	if strings.HasPrefix(strings.ToLower(p.MessageText), serverCommandFilter) {
		reply = c.applyFilterCommand(p.MessageText)
	}
	// Long filter queries use several APRS messages, each within the 67-byte
	// text limit. Replies are session-local and never enter the relay bus.
	for len(reply) > 0 {
		end := min(67, len(reply))
		c.serverMessageID = (c.serverMessageID + 1) % (36 * 36 * 36 * 36)
		id := strconv.FormatUint(uint64(c.serverMessageID), 36)
		if err := c.Send(prefix + reply[:end] + "{" + id); err != nil {
			return
		}
		reply = reply[end:]
	}
}
