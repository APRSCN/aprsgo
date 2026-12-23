package dataplane

import "strings"

// The AEA monitor format lists digipeaters before the destination, with
// '>' separators. A gateway may already have appended a comma-delimited
// Q or I suffix. Leave the information bytes entirely outside the conversion.
func normaliseAEA(raw string) (string, error) {
	head, _, _ := strings.Cut(raw, ":")
	source, rest, ok := strings.Cut(head, ">")
	if !ok || !strings.Contains(rest, ">") {
		return raw, nil
	}
	route, suffix, hasSuffix := strings.Cut(rest, ",")
	if hasSuffix {
		first, others, more := strings.Cut(suffix, ",")
		if !more || others == "" || strings.Contains(suffix, ">") || !(len(first) == 3 && first[0] == 'q' || others == "I") {
			return "", ErrInvalidFrame
		}
	}
	last := strings.LastIndexByte(route, '>')
	if last < 1 || last == len(route)-1 {
		return "", ErrInvalidFrame
	}
	via, destination := route[:last], route[last+1:]
	for hop := range strings.SplitSeq(via, ">") {
		if hop == "" || len(hop) == 3 && hop[0] == 'q' {
			return "", ErrInvalidFrame
		}
	}
	return source + ">" + destination + "," + strings.ReplaceAll(via, ">", ",") + raw[len(source)+1+len(route):], nil
}
