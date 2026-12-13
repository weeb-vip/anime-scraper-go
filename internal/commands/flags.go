package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
)

// dataFlag registers -D/--data.
func dataFlag(cmd *cobra.Command, target *string) {
	cmd.Flags().StringVarP(target, "data", "D", "",
		fmt.Sprintf("Comma-separated data to scrape: %s. 'main' (metadata + seasons) is always scraped; this limits the extra crawls. Defaults to all. e.g. --data main,episodes",
			strings.Join(myanimelist.AllDataTypes, ", ")))
}

// parseData reads --data, warning about unknown values.
func parseData(a *app, raw string) []string {
	if raw == "" {
		return nil
	}
	valid, invalid := myanimelist.ParseDataFlag(raw)
	if len(invalid) > 0 {
		a.log.Warn(context.Background(), "Ignoring unknown --data values: %s. Valid: %s", strings.Join(invalid, ", "), strings.Join(myanimelist.AllDataTypes, ", "))
	}
	return valid
}

// readURLFile reads a JSON array of URLs.
func readURLFile(path string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var urls []string
	if err := json.Unmarshal(raw, &urls); err != nil {
		return nil, fmt.Errorf("%s: want a JSON array of URLs: %w", path, err)
	}
	return urls, nil
}

var reLineBreak = regexp.MustCompile(`\r?\n`)

// readLines reads a newline-separated list (the --exclude-file format).
func readLines(path string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	return reLineBreak.Split(string(raw), -1), nil
}
