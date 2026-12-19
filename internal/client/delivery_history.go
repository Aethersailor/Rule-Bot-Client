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
	mu      sync.Mutex
	file    *os.File
	writer  *bufio.Writer
	reserve int64
	set     *fingerprintSet
	bytes   int64
}

// The checkpoint commits the receipt length together with the two input cursors.
// A tail beyond that boundary was written before an interrupted checkpoint.
func openDeliveryHistory(path, cachePath string, committed int64) (*deliveryHistory, error) {
	flags := os.O_RDWR
	if committed == 0 {
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	h := &deliveryHistory{
		file: file, writer: bufio.NewWriterSize(file, outputBufferSize),
		set: newFingerprintSet(cachePath), bytes: committed,
	}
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
	reader := bufio.NewReaderSize(file, outputBufferSize)
	var key fingerprint
	for i := int64(0); i < committed; i += 16 {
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
	if h.reserve < int64(len(key)) {
		if err := ensureStorageReserve(h.file.Name(), outputBufferSize); err != nil {
			return fmt.Errorf("preserve Rule-Bot receipt storage reserve: %w", err)
		}
		h.reserve = outputBufferSize
	}
	h.reserve -= int64(len(key))
	if _, err := h.writer.Write(key[:]); err != nil {
		return fmt.Errorf("write Rule-Bot receipt: %w", err)
	}
	h.bytes += int64(len(key))
	if syncNow {
		return h.sync()
	}
	return nil
}

func (h *deliveryHistory) sync() error {
	if err := h.writer.Flush(); err != nil {
		return fmt.Errorf("flush Rule-Bot receipts: %w", err)
	}
	return h.file.Sync()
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
		item.domain, item.proof = domain, proof
		if err := queue.append(domain, proof); err != nil {
			return err
		}
		pending = append(pending, item)
		if _, err := index.Add(domain); err != nil {
			return err
		}
	}
	state.EligibleOffset = queue.next
	err := scanDeliveryRecords(output, 0, state.Offset, false, func(raw, _ string) error {
		domain, _ := rules.candidate(raw, raw, cfg, true)
		if domain != "" && !pendingTargets[domain] {
			return history.record(domain, false)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := enqueueHistoricalOutput(output, state.Offset, end, queue, history, rules, cfg, index); err != nil {
		return err
	}
	if err := history.sync(); err != nil {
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
	return scanDeliveryRecords(output, start, end, false, func(raw, _ string) error {
		domain, proof := rules.candidate(raw, raw, cfg, true)
		if domain == "" {
			return nil
		}
		sent, err := history.contains(domain)
		if err != nil || sent {
			return err
		}
		add, err := index.Add(domain)
		if err != nil || !add {
			return err
		}
		return queue.append(domain, proof)
	})
}

type eligibleLog struct {
	file    *os.File
	buffer  *bufio.Writer
	next    int64
	reserve int64
	size    atomic.Int64
	ready   chan struct{}
}

func openEligibleLog(path string, state ruleBotState) (*eligibleLog, error) {
	// O_APPEND denies truncation on Windows. The sole writer starts at
	// the repaired end; all sender reads use independent offsets.
	flags := os.O_RDWR | os.O_CREATE
	if state.Version < ruleBotStateVersion {
		flags |= os.O_TRUNC
	} else if state.EligibleOffset != 0 {
		flags = os.O_RDWR
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	end, err := file.Seek(0, io.SeekEnd)
	if err == nil {
		err = checkLineBoundary(file, state.EligibleOffset, end)
	}
	if err == nil && end > 0 {
		// Only discard an incomplete append beyond the committed boundary.
		start := max(int64(0), end-512)
		tail := make([]byte, end-start)
		if _, err = file.ReadAt(tail, start); err == nil && tail[len(tail)-1] != '\n' {
			end = start + int64(strings.LastIndexByte(string(tail), '\n')+1)
			if (start > 0 && end == start) || end < state.EligibleOffset {
				err = errors.New("invalid Rule-Bot eligible journal tail")
			} else if err = file.Truncate(end); err == nil {
				_, err = file.Seek(end, io.SeekStart)
			}
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	log := &eligibleLog{file: file, next: end, buffer: bufio.NewWriterSize(file, outputBufferSize), ready: make(chan struct{}, 1)}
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

// Publish only after both journals are durable. A buffered wakeup covers
// appends between the sender's last size check and its wait.
func (l *eligibleLog) publish() {
	if l.size.Load() == l.next {
		return
	}
	l.size.Store(l.next)
	select {
	case l.ready <- struct{}{}:
	default:
	}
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
	return scanDeliveryRecords(l.file, state.EligibleOffset, end, true, func(domain, proof string) error {
		if target := rules.queuedTarget(domain, proof, cfg); target != "" {
			_, err := index.Add(target)
			return err
		}
		return nil
	})
}

func scanDeliveryRecords(file *os.File, start, end int64, eligible bool, visit func(string, string) error) error {
	if start == end {
		return nil
	}
	reader := bufio.NewReaderSize(io.NewSectionReader(file, start, end-start), outputBufferSize)
	for start < end {
		domain, proof, next, err := readDeliveryLine(reader, start, eligible)
		if err != nil {
			return err
		}
		if err := visit(domain, proof); err != nil {
			return err
		}
		start = next
	}
	return nil
}

func readDeliveryRecord(file *os.File, offset, end int64, eligible bool) (string, string, int64, error) {
	bufferSize := 4096
	if eligible {
		bufferSize = 512
	}
	reader := bufio.NewReaderSize(io.NewSectionReader(file, offset, end-offset), bufferSize)
	return readDeliveryLine(reader, offset, eligible)
}

func readDeliveryLine(reader *bufio.Reader, offset int64, eligible bool) (string, string, int64, error) {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return "", "", offset, fmt.Errorf("read durable Rule-Bot input: %w", err)
	}
	raw := string(line[:len(line)-1])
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
