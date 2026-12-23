package listener

import (
	"strings"

	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/metrics"
	aprsclient "github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
)

// serverCommandFilter is the in-band login/comment keyword that introduces a
// filter specification ("... filter <spec>"). It also delimits the end of a
// preceding filter spec when it recurs.
const serverCommandFilter = "filter"

// setFilter validates before atomically replacing the active filter.
func (c *clientSession) setFilter(f string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.setFilterLocked(f)
}

func (c *clientSession) setFilterLocked(f string) error {
	compiled, err := c.compileFilter(f)
	if err != nil {
		return err
	}
	c.filter = compiled.String()
	c.compiledFilter = compiled
	return nil
}

func (c *clientSession) compileFilter(spec string) (*filter.Filter, error) {
	if c.directiveMode {
		return filter.CompileAccepted(spec)
	}
	return filter.CompileChecked(spec)
}

// processPacket processes received packet from client
func (s *tcpServer) processPacket(c *clientSession, packet string) {
	switch {
	case isLoginCommand(packet):
		s.handleLogin(c, packet)
	case strings.HasPrefix(packet, "#"):
		s.handleComment(c, packet)
	case strings.Contains(packet, ">"):
		s.handleAPRSData(c, packet)
		c.metadata = nil

		c.updateCounters(func(st *metrics.Counters) { st.AddReceivedPackets(1) })
	default:
		c.metadata = nil
		c.updateCounters(func(st *metrics.Counters) { st.AddReceivedErrors(1) })
	}
}

// handleComment processes comment/keepalive lines and in-band server commands.
// A "#filter <spec>" line replaces (not appends) the client's filter.
func (s *tcpServer) handleComment(client *clientSession, packet string) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if strings.HasPrefix(packet, "#is2-meta ") {
		if client.loggedIn && client.mode == aprsclient.IGate && (client.listenerConfig == nil || !client.listenerConfig.noIS2) {
			client.metadata = is2.Metadata(packet)
		}
		return
	}
	if strings.HasPrefix(packet, "#is2 ") {
		return
	}
	// Allow text before the filter keyword in a comment
	if start := strings.Index(strings.ToLower(packet), serverCommandFilter); start >= 0 {
		if !client.loggedIn {
			_ = client.Send("# login required")
			return
		}
		if client.directiveMode && strings.EqualFold(strings.TrimSpace(packet[start:]), "filter?") {
			_ = client.Send("# filters: " + client.filter)
			return
		}
		_ = client.Send("# " + client.applyFilterCommand(packet[start:]))
		return
	}
	_ = client.Send("# pong")
}

// applyFilterCommand runs under the session lock; invalid updates keep old rules.
func (c *clientSession) applyFilterCommand(command string) string {
	if strings.EqualFold(strings.TrimSpace(command), "filter?") {
		return "filter " + c.filter + " active"
	}
	keyword, spec, _ := cutCommand(command)
	if !strings.EqualFold(keyword, serverCommandFilter) {
		return "invalid filter command"
	}
	spec = strings.TrimSpace(spec)
	reset := strings.EqualFold(spec, "default")
	if reset {
		spec = ""
	}
	if err := c.setFilterLocked(spec); err != nil {
		return "invalid filter: " + err.Error()
	}
	if reset {
		return "User filters reset to default"
	}
	return "filter " + c.filter + " active"
}
