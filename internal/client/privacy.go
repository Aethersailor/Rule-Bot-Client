package client

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
)

const maxExcludeFileSize = 1024 * 1024

var domainLogKey = func() [32]byte {
	var key [32]byte
	rand.Read(key[:])
	return key
}()

func domainReference(domain string) string {
	digest := hmac.New(sha256.New, domainLogKey[:])
	_, _ = digest.Write([]byte(strings.ToLower(strings.TrimSpace(domain))))
	return hex.EncodeToString(digest.Sum(nil)[:6])
}

type deliveryPolicy struct {
	cfg   RuleBotPrivacyConfig
	mu    sync.Mutex
	info  os.FileInfo
	rules *deliveryExclusions
}

type deliveryExclusions struct {
	suffixes map[string]struct{}
	// A bare output row cannot identify which child of this parent was observed.
	partial map[string]string
}

func (p *deliveryPolicy) current(refreshFile bool) (*deliveryExclusions, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var info os.FileInfo
	if p.cfg.ExcludeFile != "" {
		var err error
		info, err = os.Stat(p.cfg.ExcludeFile)
		if err != nil {
			return nil, fmt.Errorf("stat privacy.exclude_file: %w", err)
		}
	}
	if p.rules != nil && (info == nil || (!refreshFile && os.SameFile(info, p.info) &&
		info.Size() == p.info.Size() && info.ModTime().Equal(p.info.ModTime()))) {
		return p.rules, nil
	}
	suffixes, err := loadRuleBotExclusions(p.cfg)
	if err != nil {
		return nil, err
	}
	if p.rules != nil && maps.Equal(suffixes, p.rules.suffixes) {
		p.info = info
		return p.rules, nil
	}
	children := make(map[string][]string)
	for suffix := range suffixes {
		parent, ok := projectDomain(suffix, DomainModeRegistrableDomain)
		if ok && parent != suffix {
			children[parent] = append(children[parent], suffix)
		}
	}
	rules := &deliveryExclusions{suffixes: suffixes, partial: make(map[string]string, len(children))}
	for parent, list := range children {
		slices.Sort(list)
		hash := sha256.Sum256([]byte(strings.Join(list, "\n")))
		rules.partial[parent] = hex.EncodeToString(hash[:16])
	}
	p.info, p.rules = info, rules
	return rules, nil
}

// Check the actual source before projection. An old bare output row may have
// been aggregated before the original source was available to this version.
func (r *deliveryExclusions) candidate(raw, local string, cfg RuleBotPrivacyConfig, historical bool) (string, string) {
	if isCNDomain(raw) || matchesDomainSuffix(raw, r.suffixes) {
		return "", ""
	}
	domain := local
	if cfg.reduceToRegistrableDomain() {
		var ok bool
		domain, ok = projectDomain(local, DomainModeRegistrableDomain)
		if !ok {
			return "", ""
		}
	}
	if historical && raw == domain && r.partial[domain] != "" {
		return "", ""
	}
	return domain, r.partial[domain]
}

// A pending record may predate a switch from full hostnames to registrable domains.
func (r *deliveryExclusions) queuedTarget(domain, proof string, cfg RuleBotPrivacyConfig) string {
	expected := r.partial[domain]
	if isCNDomain(domain) || matchesDomainSuffix(domain, r.suffixes) || (expected != "" && proof != expected) {
		return ""
	}
	if cfg.reduceToRegistrableDomain() {
		target, _ := projectDomain(domain, DomainModeRegistrableDomain)
		return target
	}
	return domain
}

func isCNDomain(domain string) bool {
	return domain == "cn" || strings.HasSuffix(domain, ".cn")
}

func matchesDomainSuffix(domain string, exclusions map[string]struct{}) bool {
	for {
		if _, found := exclusions[domain]; found {
			return true
		}
		_, parent, found := strings.Cut(domain, ".")
		if !found {
			return false
		}
		domain = parent
	}
}

func loadRuleBotExclusions(cfg RuleBotPrivacyConfig) (map[string]struct{}, error) {
	exclusions := make(map[string]struct{}, len(cfg.ExcludeSuffixes))
	for _, suffix := range cfg.ExcludeSuffixes {
		exclusions[suffix] = struct{}{}
	}
	if cfg.ExcludeFile == "" {
		return exclusions, nil
	}
	file, err := os.Open(cfg.ExcludeFile)
	if err != nil {
		return nil, fmt.Errorf("open privacy.exclude_file: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReader(io.LimitReader(file, maxExcludeFileSize+1))
	lineNumber := 0
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) != 0 {
			lineNumber++
			trimmed := strings.TrimSpace(line)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				normalized, ok := normalizeDomain(strings.TrimPrefix(trimmed, "."), true)
				if !ok {
					return nil, fmt.Errorf("privacy.exclude_file line %d is not a valid domain suffix", lineNumber)
				}
				exclusions[normalized] = struct{}{}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read privacy.exclude_file: %w", readErr)
		}
	}
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat privacy.exclude_file: %w", err)
	}
	if info.Size() > maxExcludeFileSize {
		return nil, fmt.Errorf("privacy.exclude_file exceeds %d bytes", maxExcludeFileSize)
	}
	return exclusions, nil
}
