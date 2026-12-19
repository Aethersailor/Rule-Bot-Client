package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/Aethersailor/Rule-Bot-Client/internal/client"
	"github.com/Aethersailor/Rule-Bot-Client/internal/openwrt"
)

var requestIDPattern = regexp.MustCompile(`^[a-f0-9]{8,64}$`)

func main() {
	os.Exit(run())
}

func run() int {
	if filepath.Base(os.Args[0]) == "rule-bot-client" {
		return runCollector()
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("rule-bot-client-openwrt " + client.VersionString())
		return 0
	}
	if len(os.Args) < 2 || len(os.Args) > 3 {
		writeResult(nil, errors.New("usage: rule-bot-client-openwrt <fixed-action> [request-id]"))
		return 2
	}
	root := ""
	testing := os.Getenv("RULE_BOT_CLIENT_TESTING") == "1"
	if testing {
		root = os.Getenv("RULE_BOT_CLIENT_ROOT")
	}
	payload, err := readPayload(root, os.Args, os.Stdin)
	if err != nil {
		writeResult(nil, err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	backend := openwrt.Backend{Root: root, Testing: testing}
	if os.Args[1] == "export_stream" && len(os.Args) == 2 {
		if err := backend.ExportDomainsTo(os.Stdout); err != nil {
			writeResult(nil, err)
			return 1
		}
		return 0
	}
	result, err := backend.Dispatch(ctx, os.Args[1], payload)
	writeResult(result, err)
	if err != nil {
		return 1
	}
	return 0
}

func readPayload(root string, args []string, stdin io.Reader) ([]byte, error) {
	if len(args) == 2 && !actionRequiresPayload(args[1]) {
		return nil, nil
	}
	var reader io.Reader = stdin
	var requestPath string
	if len(args) == 3 {
		if !requestIDPattern.MatchString(args[2]) {
			return nil, errors.New("invalid request ID")
		}
		requestPath = rootedForCLI(root, "/var/run/rule-bot-client/rpc/"+args[2]+".json")
		file, err := os.Open(requestPath)
		if err != nil {
			return nil, errors.New("request payload is unavailable")
		}
		defer file.Close()
		defer os.Remove(requestPath)
		reader = file
	}
	data, err := io.ReadAll(io.LimitReader(reader, (4<<20)+1))
	if err != nil {
		return nil, errors.New("read request payload")
	}
	if len(data) > 4<<20 {
		return nil, errors.New("request payload exceeds 4 MiB")
	}
	return data, nil
}

func actionRequiresPayload(action string) bool {
	switch action {
	case "save", "probe", "domains", "clear", "service", "restore", "restore_upload", "update_config":
		return true
	default:
		return false
	}
}

func rootedForCLI(root, path string) string {
	if root == "" || root == "/" {
		return path
	}
	return filepath.Join(root, filepath.FromSlash(path[1:]))
}

func writeResult(result any, err error) {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(true)
	if err != nil {
		_ = encoder.Encode(map[string]any{"ok": false, "error_code": openwrt.ErrorCode(err), "error": err.Error()})
		return
	}
	if result == nil {
		result = map[string]any{"ok": true}
	}
	_ = encoder.Encode(result)
}
