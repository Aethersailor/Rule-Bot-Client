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

const (
	maxInMemoryFingerprints = 64 * 1024
	fingerprintSlotSize     = int64(17)
	initialFingerprintSlots = int64(2 * maxInMemoryFingerprints)
)

type fingerprint [16]byte

type fingerprintSet struct {
	entries   map[fingerprint]struct{}
	table     *diskFingerprintTable
	cachePath string
}

type diskFingerprintTable struct {
	file     *os.File
	path     string
	base     int64
	capacity int64
	count    int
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

func (s *fingerprintSet) spill() error {
	table, err := createDiskFingerprintTable(s.cachePath)
	if err != nil {
		return fmt.Errorf("create deduplication cache: %w", err)
	}
	for key := range s.entries {
		if err := table.insertNew(key); err != nil {
			_ = table.closeAndRemove()
			return fmt.Errorf("populate deduplication cache: %w", err)
		}
	}
	s.table = table
	s.entries = nil
	return nil
}

func createDiskFingerprintTable(path string) (*diskFingerprintTable, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	fail := func(failure error) (*diskFingerprintTable, error) {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, failure
	}
	size := initialFingerprintSlots * fingerprintSlotSize
	if err := ensureStorageReserve(path, size); err != nil {
		return fail(err)
	}
	if err := file.Truncate(size); err != nil {
		return fail(err)
	}
	return &diskFingerprintTable{file: file, path: path, capacity: initialFingerprintSlots}, nil
}

func fingerprintTableBytes(capacity int64) (int64, error) {
	if capacity <= 0 || capacity > math.MaxInt64/fingerprintSlotSize {
		return 0, errors.New("deduplication cache is too large")
	}
	return capacity * fingerprintSlotSize, nil
}

func (t *diskFingerprintTable) add(key fingerprint) (bool, error) {
	found, slot, err := t.lookup(key)
	if err != nil || found {
		return false, err
	}
	if int64(t.count+1)*10 > t.capacity*7 {
		if err := t.grow(); err != nil {
			return false, err
		}
		found, slot, err = t.lookup(key)
		if err != nil || found {
			return false, err
		}
	}
	if err := t.writeSlot(slot, key); err != nil {
		return false, err
	}
	t.count++
	return true, nil
}

func (t *diskFingerprintTable) insertNew(key fingerprint) error {
	found, slot, err := t.lookup(key)
	if err != nil {
		return err
	}
	if found {
		return nil
	}
	if err := t.writeSlot(slot, key); err != nil {
		return err
	}
	t.count++
	return nil
}

func (t *diskFingerprintTable) lookup(key fingerprint) (bool, int64, error) {
	start := int64(binary.LittleEndian.Uint64(key[:8]) & uint64(t.capacity-1))
	var slotData [fingerprintSlotSize]byte
	for probe := int64(0); probe < t.capacity; probe++ {
		slot := (start + probe) & (t.capacity - 1)
		if _, err := t.file.ReadAt(slotData[:], t.base+slot*fingerprintSlotSize); err != nil {
			return false, 0, fmt.Errorf("read deduplication cache: %w", err)
		}
		if slotData[0] == 0 {
			return false, slot, nil
		}
		var stored fingerprint
		copy(stored[:], slotData[1:])
		if stored == key {
			return true, slot, nil
		}
	}
	return false, 0, errors.New("deduplication cache is full")
}

func (t *diskFingerprintTable) writeSlot(slot int64, key fingerprint) error {
	var data [fingerprintSlotSize]byte
	data[0] = 1
	copy(data[1:], key[:])
	if _, err := t.file.WriteAt(data[:], t.base+slot*fingerprintSlotSize); err != nil {
		return fmt.Errorf("write deduplication cache: %w", err)
	}
	return nil
}

func (t *diskFingerprintTable) grow() error {
	if t.capacity > math.MaxInt64/2 {
		return errors.New("deduplication cache is too large")
	}
	newCapacity := t.capacity * 2
	additional, err := fingerprintTableBytes(newCapacity)
	if err != nil {
		return err
	}
	info, err := t.file.Stat()
	if err != nil {
		return fmt.Errorf("stat deduplication cache: %w", err)
	}
	if info.Size() > math.MaxInt64-additional {
		return errors.New("deduplication cache is too large")
	}
	if err := ensureStorageReserve(t.path, additional); err != nil {
		return err
	}
	newBase := info.Size()
	if err := t.file.Truncate(newBase + additional); err != nil {
		return fmt.Errorf("grow deduplication cache: %w", err)
	}
	next := diskFingerprintTable{file: t.file, path: t.path, base: newBase, capacity: newCapacity}
	var slotData [fingerprintSlotSize]byte
	for slot := int64(0); slot < t.capacity; slot++ {
		if _, err := t.file.ReadAt(slotData[:], t.base+slot*fingerprintSlotSize); err != nil {
			return fmt.Errorf("rehash deduplication cache: %w", err)
		}
		if slotData[0] == 0 {
			continue
		}
		var key fingerprint
		copy(key[:], slotData[1:])
		if err := next.insertNew(key); err != nil {
			return fmt.Errorf("rehash deduplication cache: %w", err)
		}
	}
	t.base = next.base
	t.capacity = next.capacity
	t.count = next.count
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
	return errors.Join(t.file.Close(), os.Remove(t.path))
}
