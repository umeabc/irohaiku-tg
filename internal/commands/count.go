package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/umeabc/irohaiku-tg/internal/core"
)

// mediaMaxCount is the maximum count for /setu, /saoji, /cos and /jk.
// Telegram albums are capped at 9 here because the 10th item was hitting
// Telegram photo dimension errors in practice.
const mediaMaxCount = 9

// parseCountPrefix parses an optional leading count for /setu, /saoji, /cos and /jk:
//
//	"/setu 5 r18" -> 5, "r18"
//	"/setu r18"   -> 1, "r18"
//	"/saoji 3"    -> 3, ""
func parseCountPrefix(text string) (int, string, error) {
	tokens := strings.Fields(text)
	if len(tokens) > 0 && strings.HasPrefix(tokens[0], "@") {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return 1, "", nil
	}
	if allASCIIDigits(tokens[0]) {
		n, err := strconv.Atoi(tokens[0])
		if err != nil || n < 1 || n > mediaMaxCount {
			return 0, "", fmt.Errorf("数量需要在 1 到 %d 之间", mediaMaxCount)
		}
		return n, strings.Join(tokens[1:], " "), nil
	}
	return 1, text, nil
}

// The bridge restricts /cos and /jk to one image. The hidden /saoji command
// uses the regular count parser regardless of the frontend.
func parseMediaCount(in core.Input) (int, error) {
	if in.Bridge && !strings.EqualFold(in.Command, "saoji") {
		return 1, nil
	}
	count, _, err := parseCountPrefix(in.Args)
	return count, err
}

func allASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
