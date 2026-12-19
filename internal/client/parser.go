package client

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

const maxLogLineSize = 256 * 1024

var (
	errLineTooLong = errors.New("line exceeds configured limit")
	arrowMarker    = []byte(" --> ")
	successMarker  = []byte("match Match using ")
	failureMarker  = []byte("(match Match/)")
	errorMarker    = []byte("error:")
)

func parseLogLine(line []byte, includeFailed, includeSingleLabel bool) (string, bool, error) {
	// Mihomo normally writes this two-field object. Verify its whole shape before
	// borrowing the payload; other layouts and JSON escapes use the decoder.
	line = bytes.Trim(line, " \t\r\n")
	if rest, ok := bytes.CutPrefix(line, []byte(`{"type":"`)); ok {
		level, payload, ok := bytes.Cut(rest, []byte(`","payload":"`))
		if ok && plainJSONString(level) {
			if raw, ok := bytes.CutSuffix(payload, []byte(`"}`)); ok {
				if plainJSONString(raw) {
					return parseLogPayload(raw, includeFailed, includeSingleLabel)
				}
				if !bytes.ContainsRune(raw, '"') {
					quoted := line[len(line)-len(payload)-1 : len(line)-1]
					var decoded string
					if err := json.Unmarshal(quoted, &decoded); err != nil {
						return "", false, err
					}
					return parseLogPayload([]byte(decoded), includeFailed, includeSingleLabel)
				}
			}
		}
	}
	var message struct {
		Payload *string `json:"payload"`
	}
	if err := json.Unmarshal(line, &message); err != nil {
		return "", false, err
	}
	if message.Payload == nil {
		return "", false, errors.New("JSON payload field is missing or null")
	}
	return parseLogPayload([]byte(*message.Payload), includeFailed, includeSingleLabel)
}

func plainJSONString(value []byte) bool {
	for _, c := range value {
		if c < 0x20 || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func parseLogPayload(payload []byte, includeFailed, includeSingleLabel bool) (string, bool, error) {
	// Bind the result to the destination immediately after the first arrow.
	// Proxy names and error messages may contain their own markers.
	prefix, rest, ok := bytes.Cut(payload, arrowMarker)
	if !ok || bytes.Contains(prefix, errorMarker) {
		return "", false, nil
	}
	target, result, ok := bytes.Cut(rest, []byte(" "))
	if !ok {
		return "", false, nil
	}
	if proxy, success := bytes.CutPrefix(result, successMarker); success {
		if len(bytes.TrimSpace(proxy)) == 0 || bytes.Contains(prefix, failureMarker) {
			return "", false, nil
		}
	} else if includeFailed && bytes.HasPrefix(result, errorMarker) &&
		(len(result) == len(errorMarker) || result[len(errorMarker)] == ' ') {
		marker := bytes.LastIndex(prefix, []byte("(match "))
		if marker < 0 || (marker > 0 && prefix[marker-1] != ' ') ||
			!bytes.HasPrefix(prefix[marker:], failureMarker) {
			return "", false, nil
		}
		after := prefix[marker+len(failureMarker):]
		if len(after) != 0 && after[0] != ' ' {
			return "", false, nil
		}
	} else {
		return "", false, nil
	}
	host, port, ok := bytes.Cut(target, []byte(":"))
	if !ok || len(port) > 5 || len(bytes.TrimSpace(host)) != len(host) {
		return "", false, nil
	}
	number, err := strconv.ParseUint(string(port), 10, 16)
	if err != nil || number == 0 {
		return "", false, nil
	}
	domain, ok := normalizeDomain(string(host), includeSingleLabel)
	return domain, ok, nil
}

func readBoundedLine(reader *bufio.Reader, scratch *[]byte, limit int) ([]byte, error) {
	*scratch = (*scratch)[:0]
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(*scratch)+len(fragment) > limit {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = reader.ReadSlice('\n')
			}
			return nil, errLineTooLong
		}
		if len(*scratch) == 0 && err == nil {
			return trimLineEnding(fragment), nil
		}
		*scratch = append(*scratch, fragment...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return trimLineEnding(*scratch), err
	}
}

func trimLineEnding(line []byte) []byte {
	line = bytes.TrimSuffix(line, []byte{'\n'})
	line = bytes.TrimSuffix(line, []byte{'\r'})
	return line
}

func consumeLogStream(reader io.Reader, includeFailed, includeSingleLabel bool, submit func(string) bool, malformed func(error)) error {
	buffered := bufio.NewReaderSize(reader, 64*1024)
	var scratch []byte
	for {
		line, err := readBoundedLine(buffered, &scratch, maxLogLineSize)
		if len(line) != 0 {
			domain, ok, parseErr := parseLogLine(line, includeFailed, includeSingleLabel)
			if parseErr != nil {
				malformed(parseErr)
			} else if ok && !submit(domain) {
				return nil
			}
		}
		if errors.Is(err, errLineTooLong) {
			malformed(err)
			continue
		}
		if err != nil {
			return err
		}
	}
}
