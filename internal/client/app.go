package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	rand "math/rand/v2"
	"path/filepath"
	"sync"
	"time"
)

const (
	candidateQueueSize     = 1024
	writeQueueSize         = 1024
	maxConcurrentSnapshots = 2
	stableLogStream        = 5 * time.Second
)

func CheckConfig(cfg Config) error {
	instances, err := buildInstances(cfg)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		instance.close()
	}
	if cfg.RuleBot.Enabled {
		if _, err := resolveRuleBotToken(cfg.RuleBot); err != nil {
			return fmt.Errorf("rule_bot: %w", err)
		}
		if _, err := loadRuleBotExclusions(cfg.RuleBot.Privacy); err != nil {
			return fmt.Errorf("rule_bot: %w", err)
		}
		transport, err := buildRuleBotTransport(cfg.RuleBot)
		if err != nil {
			return fmt.Errorf("rule_bot: %w", err)
		}
		transport.CloseIdleConnections()
	}
	return nil
}

func Run(ctx context.Context, cfg Config, logger *log.Logger) error {
	return RunWithReady(ctx, cfg, logger, nil)
}

// RunWithReady calls ready once after all local resources are initialized.
// A quiet controller need not send headers or emit any events for this to happen.
func RunWithReady(ctx context.Context, cfg Config, logger *log.Logger, ready func()) error {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	instances, err := buildInstances(cfg)
	if err != nil {
		return err
	}
	defer func() {
		for _, instance := range instances {
			instance.close()
		}
	}()
	for _, instance := range instances {
		if instance.config.TLS.InsecureSkipVerify {
			logger.Printf("WARN instance=%s TLS certificate verification is disabled", instance.config.Name)
		}
	}

	outputCachePath := ""
	ruleBotCachePath := ""
	if cfg.RuntimeCacheDir != "" {
		outputCachePath = filepath.Join(cfg.RuntimeCacheDir, "domains.dedupe-cache")
		ruleBotCachePath = filepath.Join(cfg.RuntimeCacheDir, "rulebot.dedupe-cache")
	}
	store, seen, err := openOutput(cfg.Output, cfg.FlushInterval.Value(), outputCachePath)
	if err != nil {
		return err
	}
	defer store.Close()
	logger.Printf("INFO output=%s domain_mode=%s existing_domains=%d", cfg.Output, cfg.DomainMode, seen.Len())
	var sender *ruleBotSender
	if cfg.RuleBot.Enabled {
		delivery := cfg.RuleBot
		if cfg.DomainMode == DomainModeRegistrableDomain {
			delivery.Privacy.ReduceToRegistrableDomain = nil
		}
		sender, err = openRuleBotSender(delivery, store, ruleBotCachePath)
		if err != nil {
			return fmt.Errorf("initialize Rule-Bot sender: %w", err)
		}
		defer sender.Close()
		logger.Printf(
			"INFO rule_bot enabled send_existing=%t state=%s privacy_registrable=%t proxy=%s",
			cfg.RuleBot.SendExisting,
			cfg.RuleBot.StateFile,
			cfg.RuleBot.Privacy.reduceToRegistrableDomain(),
			ruleBotProxyMode(cfg.RuleBot),
		)
	}

	reporter := newStatusReporter(cfg, store, seen.Len())
	if reporter != nil {
		statusDone := make(chan struct{})
		statusStopped := make(chan struct{})
		go func() {
			reporter.run(statusDone)
			close(statusStopped)
		}()
		defer func() {
			close(statusDone)
			<-statusStopped
		}()
	}
	if ready != nil {
		ready()
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	candidates := make(chan string, candidateQueueSize)
	writes := make(chan capturedDomain, writeQueueSize)
	writerResult := make(chan error, 1)
	writerDone := make(chan struct{})
	go func() {
		var eligible *eligibleLog
		if sender != nil {
			eligible = sender.eligible
		}
		err := store.Run(writes, eligible)
		writerResult <- err
		close(writerDone)
	}()
	senderResult := make(chan error, 1)
	if sender != nil {
		go func() {
			senderResult <- sender.Run(runCtx, logger)
		}()
	}

	var processor sync.WaitGroup
	processorResult := make(chan error, 1)
	processor.Add(1)
	go func() {
		defer processor.Done()
		defer close(writes)
		var processorErr error
		defer func() { processorResult <- processorErr }()
		for raw := range candidates {
			domain, ok := projectDomain(raw, cfg.DomainMode)
			if !ok {
				continue
			}
			added, err := seen.Add(domain)
			if err != nil {
				processorErr = fmt.Errorf("index captured domain: %w", err)
				return
			}
			record := capturedDomain{domain: domain, newOutput: added}
			if sender != nil {
				record.outgoing, record.proof, err = sender.capture(raw, domain)
				if err != nil {
					processorErr = err
					return
				}
			}
			if !added && record.outgoing == "" {
				continue
			}
			if added {
				reporter.acceptedDomain()
			}
			select {
			case writes <- record:
			case <-writerDone:
				return
			}
		}
	}()

	var readers sync.WaitGroup
	snapshotSlots := make(chan struct{}, maxConcurrentSnapshots)
	for _, instance := range instances {
		readers.Add(1)
		go func(instance *controllerInstance) {
			defer readers.Done()
			runInstance(runCtx, instance, cfg, candidates, logger, reporter, snapshotSlots)
		}(instance)
	}

	var fatal error
	writerConsumed := false
	senderConsumed := false
	processorConsumed := false
	select {
	case <-ctx.Done():
		logger.Printf("INFO shutdown requested")
	case err := <-writerResult:
		writerConsumed = true
		fatal = err
		if err != nil {
			logger.Printf("ERROR output failure: %v", err)
		}
	case err := <-senderResult:
		senderConsumed = true
		fatal = err
		if err != nil {
			logger.Printf("ERROR Rule-Bot sender failure: %v", err)
		}
	case err := <-processorResult:
		processorConsumed = true
		fatal = err
		if err != nil {
			logger.Printf("ERROR domain index failure: %v", err)
		}
	}
	cancel()
	readers.Wait()
	close(candidates)
	processor.Wait()
	if !processorConsumed {
		processorErr := <-processorResult
		if fatal == nil {
			fatal = processorErr
		}
	}
	if !writerConsumed {
		writerErr := <-writerResult
		if fatal == nil {
			fatal = writerErr
		}
	}
	if sender != nil && !senderConsumed {
		senderErr := <-senderResult
		if fatal == nil {
			fatal = senderErr
		}
	}
	if fatal != nil {
		return fatal
	}
	if sender != nil {
		if err := sender.checkpoint(true); err != nil {
			return err
		}
	}
	logger.Printf("INFO stopped")
	return nil
}

func ruleBotProxyMode(cfg RuleBotConfig) string {
	switch {
	case cfg.ProxyURL != "":
		return "configured"
	case cfg.ProxyFromEnvironment:
		return "environment"
	default:
		return "direct"
	}
}

func runInstance(ctx context.Context, instance *controllerInstance, cfg Config, candidates chan<- string, logger *log.Logger, reporter *statusReporter, snapshotSlots chan struct{}) {
	delay := instance.config.Reconnect.InitialDelay.Value()
	maxDelay := instance.config.Reconnect.MaxDelay.Value()
	lastError := ""
	lastErrorLog := time.Time{}
	outageStarted := time.Time{}
	retryAttempts := 0
	snapshotSlot := make(chan struct{}, 1)
	var snapshots sync.WaitGroup
	defer snapshots.Wait()

	submit := func(domain string) bool {
		select {
		case candidates <- domain:
			reporter.event(instance.config.Name)
			return true
		case <-ctx.Done():
			return false
		}
	}
	for {
		body, err := instance.openLogs(ctx)
		if err == nil {
			opened := time.Now()
			reporter.connected(instance.config.Name)
			if outageStarted.IsZero() {
				logger.Printf("INFO instance=%s connected url=%s", instance.config.Name, instance.config.URL)
			} else {
				logger.Printf(
					"INFO instance=%s connected url=%s recovered_after=%s attempts=%d",
					instance.config.Name,
					instance.config.URL,
					time.Since(outageStarted).Round(time.Millisecond),
					retryAttempts,
				)
			}
			select {
			case snapshotSlot <- struct{}{}:
				snapshots.Add(1)
				go func() {
					defer snapshots.Done()
					defer func() { <-snapshotSlot }()
					select {
					case snapshotSlots <- struct{}{}:
						defer func() { <-snapshotSlots }()
					case <-ctx.Done():
						return
					}
					snapshotCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
					defer cancel()
					if snapshotErr := instance.snapshot(snapshotCtx, cfg.IncludeSingleLabelHosts, submit); snapshotErr != nil && ctx.Err() == nil {
						logger.Printf("WARN instance=%s connections snapshot failed: %v", instance.config.Name, snapshotErr)
					}
				}()
			default:
			}

			malformedCount := 0
			err = consumeLogStream(body, cfg.IncludeFailedConnections, cfg.IncludeSingleLabelHosts, submit, func(parseErr error) {
				malformedCount++
				if malformedCount == 1 || malformedCount%1000 == 0 {
					logger.Printf("WARN instance=%s malformed_log_lines=%d last_error=%v", instance.config.Name, malformedCount, parseErr)
				}
			})
			_ = body.Close()
			// A controller may accept /logs and close it immediately. Only
			// reset backoff after a stable stream, including a quiet one.
			if time.Since(opened) >= stableLogStream {
				delay = instance.config.Reconnect.InitialDelay.Value()
				lastError = ""
				outageStarted = time.Time{}
				retryAttempts = 0
			}
		}
		if ctx.Err() != nil {
			return
		}
		if outageStarted.IsZero() {
			outageStarted = time.Now()
		}
		retryAttempts++

		wait := jitter(delay)
		var httpStatus *statusError
		if errors.As(err, &httpStatus) && (httpStatus.code == 401 || httpStatus.code == 403) && wait < 30*time.Second {
			wait = 30 * time.Second
		}
		errorText := err.Error()
		reporter.disconnected(instance.config.Name, err, wait)
		if errorText != lastError || time.Since(lastErrorLog) >= 5*time.Minute {
			logger.Printf(
				"WARN instance=%s disconnected error=%v retry_in=%s attempt=%d",
				instance.config.Name,
				err,
				wait.Round(time.Millisecond),
				retryAttempts,
			)
			lastError = errorText
			lastErrorLog = time.Now()
		}
		if !waitForRetry(ctx, wait) {
			return
		}
		if delay < maxDelay/2 {
			delay *= 2
		} else {
			delay = maxDelay
		}
	}
}

func jitter(delay time.Duration) time.Duration {
	spread := delay / 5
	if spread <= 0 {
		return delay
	}
	return delay - spread + time.Duration(rand.Uint64N(uint64(spread*2)+1))
}
