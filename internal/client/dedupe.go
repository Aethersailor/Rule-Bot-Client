package client

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

const maxInMemoryFingerprints = 64 * 1024

type fingerprint [16]byte

type fingerprintSet struct {
	entries   map[fingerprint]struct{}
	table     *diskFingerprintTable
	cachePath string
}

type diskFingerprintTable struct {
	file  *os.File
	pages int64
	count int
}

func newFingerprintSet(cachePath string) *fingerprintSet {
	return &fingerprintSet{
		entries:   make(map[fingerprint]struct{}, 1024),
		cachePath: cachePath,
	}
}

func domainFingerprint(domain string) fingerprint {
	sum := sha256.Sum256([]byte(domain))
	return fingerprint(sum[:16])
}

func (s *fingerprintSet) contains(key fingerprint) (bool, error) {
	if s.table != nil {
		found, _, err := s.table.lookup(key)
		return found, err
	}
	_, found := s.entries[key]
	return found, nil
}

func (s *fingerprintSet) Add(domain string) (bool, error) {
	return s.addKey(domainFingerprint(domain))
}

func (s *fingerprintSet) addKey(key fingerprint) (bool, error) {
	if s.table != nil {
		return s.table.add(key)
	}
	if _, exists := s.entries[key]; exists {
		return false, nil
	}
	if len(s.entries) < maxInMemoryFingerprints {
		s.entries[key] = struct{}{}
		return true, nil
	}
	if err := s.spill(); err != nil {
		return false, err
	}
	return s.table.add(key)
}

// Each page stores dense 17-byte slots (presence byte plus fingerprint).
// The last byte signals that a previous split may have left keys farther
// along the probe sequence. The file is a disposable cache, never a journal.
const (
	fingerprintSlotSize = 17
	fingerprintPageSize = 4096
	slotsPerPage        = (fingerprintPageSize - 1) / fingerprintSlotSize
	initialPages        = 512
)

type fingerprintPage [fingerprintPageSize]byte

func (key fingerprint) hash() int64 {
	return int64(binary.LittleEndian.Uint64(key[:8]))
}

func (s *fingerprintSet) spill() error {
	if err := os.MkdirAll(filepath.Dir(s.cachePath), 0o750); err != nil {
		return fmt.Errorf("create deduplication cache directory: %w", err)
	}
	file, err := os.OpenFile(s.cachePath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("create deduplication cache: %w", err)
	}
	table := &diskFingerprintTable{file: file, pages: initialPages}
	if err := table.populate(s.entries); err != nil {
		_ = table.closeAndRemove()
		return fmt.Errorf("populate deduplication cache: %w", err)
	}
	s.table = table
	s.entries = nil
	return nil
}

// Partition the in-memory keys in two passes using just one packed copy
// (1 MiB at the spill threshold). Write each page once in file order.
func (t *diskFingerprintTable) populate(entries map[fingerprint]struct{}) error {
	if err := ensureStorageReserve(t.file.Name(), initialPages*fingerprintPageSize); err != nil {
		return err
	}
	var offsets [initialPages + 1]int
	for key := range entries {
		offsets[key.hash()&(initialPages-1)]++
	}
	for page := 1; page <= initialPages; page++ {
		offsets[page] += offsets[page-1]
	}
	keys := make([]fingerprint, len(entries))
	for key := range entries {
		page := key.hash() & (initialPages - 1)
		offsets[page]--
		keys[offsets[page]] = key
	}
	for i := range initialPages {
		var page fingerprintPage
		group := keys[offsets[i]:offsets[i+1]]
		for slot, key := range group[:min(len(group), slotsPerPage)] {
			page.put(slot, key)
			t.count++
		}
		if _, err := t.file.Write(page[:]); err != nil {
			return err
		}
	}
	// An uneven distribution can fill a page before its neighbors.
	for i := range initialPages {
		for slot := offsets[i] + slotsPerPage; slot < offsets[i+1]; slot++ {
			if _, err := t.add(keys[slot]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *fingerprintPage) put(slot int, key fingerprint) {
	i := slot * fingerprintSlotSize
	p[i] = 1
	copy(p[i+1:i+fingerprintSlotSize], key[:])
}

func (t *diskFingerprintTable) lookup(key fingerprint) (bool, int64, error) {
	free := int64(-1)
	var page fingerprintPage
	for probe := int64(0); probe < t.pages; probe++ {
		index := (key.hash() ^ probe) & (t.pages - 1)
		base := index * fingerprintPageSize
		if _, err := t.file.ReadAt(page[:], base); err != nil {
			return false, 0, fmt.Errorf("read deduplication cache: %w", err)
		}
		for i := 0; i < slotsPerPage*fingerprintSlotSize; i += fingerprintSlotSize {
			if page[i] == 0 {
				if free < 0 {
					free = base + int64(i)
				}
				if page[fingerprintPageSize-1] == 0 {
					return false, free, nil
				}
				break
			}
			if fingerprint(page[i+1:i+fingerprintSlotSize]) == key {
				return true, 0, nil
			}
		}
	}
	if free >= 0 {
		return false, free, nil
	}
	return false, 0, errors.New("deduplication cache is full")
}

func (t *diskFingerprintTable) add(key fingerprint) (bool, error) {
	found, offset, err := t.lookup(key)
	if err != nil || found {
		return false, err
	}
	if int64(t.count+1)*4 > t.pages*slotsPerPage*3 {
		if err := t.grow(); err != nil {
			return false, err
		}
		return t.add(key)
	}
	var slot [fingerprintSlotSize]byte
	slot[0] = 1
	copy(slot[1:], key[:])
	if _, err := t.file.WriteAt(slot[:], offset); err != nil {
		return false, fmt.Errorf("write deduplication cache: %w", err)
	}
	t.count++
	return true, nil
}

// Doubling exposes one more hash bit. XOR probing keeps all earlier probes
// in the same half as their key, so a page can be split independently in
// place. Retain probe continuity even when a formerly full page gains space.
func (t *diskFingerprintTable) grow() error {
	if t.pages > math.MaxInt64/(2*fingerprintPageSize) {
		return errors.New("deduplication cache is too large")
	}
	if err := ensureStorageReserve(t.file.Name(), t.pages*fingerprintPageSize); err != nil {
		return err
	}
	var old fingerprintPage
	for index := range t.pages {
		if _, err := t.file.ReadAt(old[:], index*fingerprintPageSize); err != nil {
			return fmt.Errorf("read deduplication cache for growth: %w", err)
		}
		var split [2]fingerprintPage
		var counts [2]int
		for i := 0; i < slotsPerPage*fingerprintSlotSize && old[i] != 0; i += fingerprintSlotSize {
			key := fingerprint(old[i+1 : i+fingerprintSlotSize])
			half := 0
			if key.hash()&t.pages != 0 {
				half = 1
			}
			split[half].put(counts[half], key)
			counts[half]++
		}
		for half := range split {
			if counts[0]+counts[1] == slotsPerPage || old[fingerprintPageSize-1] != 0 {
				split[half][fingerprintPageSize-1] = 1
			}
			offset := (index + int64(half)*t.pages) * fingerprintPageSize
			if _, err := t.file.WriteAt(split[half][:], offset); err != nil {
				return fmt.Errorf("grow deduplication cache: %w", err)
			}
		}
	}
	t.pages *= 2
	return nil
}

func (s *fingerprintSet) Len() int {
	if s.table != nil {
		return s.table.count
	}
	return len(s.entries)
}

func (s *fingerprintSet) Close() error {
	if s.table == nil {
		return nil
	}
	err := s.table.closeAndRemove()
	s.table = nil
	return err
}

func (t *diskFingerprintTable) closeAndRemove() error {
	return errors.Join(t.file.Close(), os.Remove(t.file.Name()))
}
