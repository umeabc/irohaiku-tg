package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/umeabc/irohaiku-tg/internal/core"
)

const mediaMaxCount = 10

// parseCountPrefix parses an optional leading count for /setu and /saoji:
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

// parseMediaCount parses the optional count prefix for /cos and /jk.
// Calls from the AstrBot bridge ignore any count argument and return 1 image.
func parseMediaCount(in core.Input) (int, error) {
	if in.Bridge {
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
