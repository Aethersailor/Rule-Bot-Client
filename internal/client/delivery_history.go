package client

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

type deliveryHistory struct {
	mu    sync.Mutex
	file  *os.File
	set   *fingerprintSet
	bytes int64
}

// The checkpoint commits the receipt length together with the two input cursors.
// A tail beyond that boundary was written before an interrupted checkpoint.
func openDeliveryHistory(path, cachePath string, committed int64) (*deliveryHistory, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	h := &deliveryHistory{file: file, set: newFingerprintSet(cachePath), bytes: committed}
	fail := func(err error) (*deliveryHistory, error) {
		_ = h.close()
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return fail(err)
	}
	if info.Size() < committed {
		return fail(errors.New("Rule-Bot receipts are shorter than the checkpoint"))
	}
	if info.Size() > committed {
		if err := file.Truncate(committed); err != nil {
			return fail(err)
		}
	}
	reader := bufio.NewReader(file)
	for i := int64(0); i < committed; i += 16 {
		var key fingerprint
		if _, err := io.ReadFull(reader, key[:]); err != nil {
			return fail(err)
		}
		if _, err := h.set.addKey(key); err != nil {
			return fail(err)
		}
	}
	return h, nil
}

func (h *deliveryHistory) close() error { return errors.Join(h.file.Close(), h.set.Close()) }

func (h *deliveryHistory) contains(domain string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.set.contains(domainFingerprint(domain))
}

func (h *deliveryHistory) record(domain string, syncNow bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := domainFingerprint(domain)
	added, err := h.set.addKey(key)
	if err != nil || !added {
		return err
	}
	if _, err := h.file.Write(key[:]); err != nil {
		return fmt.Errorf("write Rule-Bot receipt: %w", err)
	}
	h.bytes += int64(len(key))
	if syncNow {
		return h.file.Sync()
	}
	return nil
}

func migrateRuleBotState(output *os.File, end int64, state *ruleBotState, queue *eligibleLog, history *deliveryHistory, rules *deliveryExclusions, cfg RuleBotPrivacyConfig, index *fingerprintSet) error {
	if err := checkLineBoundary(output, state.Offset, end); err != nil {
		return err
	}
	// Old checkpoints contain no receipts. Exclude pending targets before
	// inferring acknowledgements from their already scanned prefix.
	pendingTargets := make(map[string]bool, len(state.Pending))
	var pending []ruleBotPending
	for _, item := range state.Pending {
		if err := checkLineBoundary(output, item.Offset, state.Offset); err != nil {
			return err
		}
		raw, _, _, err := readDeliveryRecord(output, item.Offset, state.Offset, false)
		if err != nil {
			return err
		}
		domain, proof := rules.candidate(raw, raw, cfg, true)
		if domain == "" || pendingTargets[domain] {
			continue
		}
		pendingTargets[domain] = true
		item.Offset = queue.next
		if err := queue.append(domain, proof); err != nil {
			return err
		}
		pending = append(pending, item)
		if _, err := index.Add(domain); err != nil {
			return err
		}
	}
	state.EligibleOffset = queue.next
	for offset := int64(0); offset < state.Offset; {
		raw, _, next, err := readDeliveryRecord(output, offset, state.Offset, false)
		if err != nil {
			return err
		}
		domain, _ := rules.candidate(raw, raw, cfg, true)
		if domain != "" && !pendingTargets[domain] {
			if err := history.record(domain, false); err != nil {
				return err
			}
		}
		offset = next
	}
	if err := enqueueHistoricalOutput(output, state.Offset, end, queue, history, rules, cfg, index); err != nil {
		return err
	}
	if err := history.file.Sync(); err != nil {
		return err
	}
	if err := queue.sync(); err != nil {
		return err
	}
	queue.size.Store(queue.next)
	state.Version = ruleBotStateVersion
	state.Offset = end
	state.Pending = pending
	state.SentBytes = history.bytes
	return nil
}

func enqueueHistoricalOutput(output *os.File, start, end int64, queue *eligibleLog, history *deliveryHistory, rules *deliveryExclusions, cfg RuleBotPrivacyConfig, index *fingerprintSet) error {
	if err := checkLineBoundary(output, start, end); err != nil {
		return err
	}
	for offset := start; offset < end; {
		raw, _, next, err := readDeliveryRecord(output, offset, end, false)
		if err != nil {
			return err
		}
		offset = next
		domain, proof := rules.candidate(raw, raw, cfg, true)
		if domain == "" {
			continue
		}
		sent, err := history.contains(domain)
		if err != nil {
			return err
		}
		if sent {
			continue
		}
		add, err := index.Add(domain)
		if err != nil {
			return err
		}
		if add {
			if err := queue.append(domain, proof); err != nil {
				return err
			}
		}
	}
	return nil
}

type eligibleLog struct {
	file    *os.File
	buffer  *bufio.Writer
	next    int64
	reserve int64
	size    atomic.Int64
}

func openEligibleLog(path string, reset bool) (*eligibleLog, error) {
	flags := os.O_RDWR | os.O_CREATE | os.O_APPEND
	if reset {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	end, err := file.Seek(0, io.SeekEnd)
	if err == nil && end > 0 {
		// Only a final, incomplete append can be discarded. Committed offsets
		// are checked against the repaired size before the sender starts.
		start := max(int64(0), end-512)
		tail := make([]byte, end-start)
		if _, err = file.ReadAt(tail, start); err == nil && tail[len(tail)-1] != '\n' {
			end = start + int64(strings.LastIndexByte(string(tail), '\n')+1)
			if start > 0 && end == start {
				err = errors.New("invalid Rule-Bot eligible journal tail")
			} else {
				err = file.Truncate(end)
			}
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	log := &eligibleLog{file: file, next: end, buffer: bufio.NewWriterSize(file, outputBufferSize)}
	log.size.Store(end)
	return log, nil
}

func (l *eligibleLog) append(domain, proof string) error {
	line := proof + " " + domain + "\n"
	growth := int64(len(line))
	if l.reserve < growth {
		if err := ensureStorageReserve(l.file.Name(), storageCheckWindow); err != nil {
			return err
		}
		l.reserve = storageCheckWindow
	}
	l.reserve -= growth
	if _, err := l.buffer.WriteString(line); err != nil {
		return err
	}
	l.next += growth
	return nil
}

func (l *eligibleLog) sync() error {
	if l.next == l.size.Load() {
		return nil
	}
	if err := l.buffer.Flush(); err != nil {
		return err
	}
	return l.file.Sync()
}

func checkLineBoundary(input *os.File, offset, end int64) error {
	if offset == 0 {
		return nil
	}
	if offset > end {
		return errors.New("Rule-Bot checkpoint exceeds input size")
	}
	var previous [1]byte
	if _, err := input.ReadAt(previous[:], offset-1); err != nil {
		return err
	}
	if previous[0] != '\n' {
		return errors.New("Rule-Bot checkpoint is not on a line boundary")
	}
	return nil
}

func (l *eligibleLog) resume(state *ruleBotState, index *fingerprintSet, rules *deliveryExclusions, cfg RuleBotPrivacyConfig) error {
	end := l.size.Load()
	if err := checkLineBoundary(l.file, state.EligibleOffset, end); err != nil {
		return err
	}
	for i := range state.Pending {
		item := &state.Pending[i]
		if err := checkLineBoundary(l.file, item.Offset, state.EligibleOffset); err != nil {
			return err
		}
		domain, proof, _, err := readDeliveryRecord(l.file, item.Offset, state.EligibleOffset, true)
		if err != nil {
			return err
		}
		item.domain, item.proof = domain, proof
		if target := rules.queuedTarget(domain, proof, cfg); target != "" {
			if _, err := index.Add(target); err != nil {
				return err
			}
		}
	}
	for offset := state.EligibleOffset; offset < end; {
		domain, proof, next, err := readDeliveryRecord(l.file, offset, end, true)
		if err != nil {
			return err
		}
		if target := rules.queuedTarget(domain, proof, cfg); target != "" {
			if _, err := index.Add(target); err != nil {
				return err
			}
		}
		offset = next
	}
	return nil
}

func readDeliveryRecord(file *os.File, offset, end int64, eligible bool) (string, string, int64, error) {
	reader := bufio.NewReaderSize(io.NewSectionReader(file, offset, end-offset), 512)
	line, err := reader.ReadString('\n')
	if err != nil {
		return "", "", offset, fmt.Errorf("read durable Rule-Bot input: %w", err)
	}
	raw := strings.TrimSuffix(line, "\n")
	var proof string
	if eligible {
		var found bool
		proof, raw, found = strings.Cut(raw, " ")
		if _, err := hex.DecodeString(proof); !found || (len(proof) != 0 && len(proof) != 32) || err != nil {
			return "", "", offset, errors.New("invalid Rule-Bot eligibility proof")
		}
	}
	domain, ok := normalizeDomain(raw, true)
	if !ok {
		return "", "", offset, errors.New("durable input contains an invalid domain")
	}
	return domain, proof, offset + int64(len(line)), nil
}
