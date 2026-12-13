// Package scrape_record remembers which URLs a crawl has finished, in a file,
// so a crawl that dies part way resumes instead of starting over.
package scrape_record

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"
)

type ScrapeRecordServiceImpl interface {
	RecordSuccess(url string) error
	ScrapedURLs() (map[string]bool, error)
}

type ScrapeRecordService struct {
	path string
	mu   sync.Mutex
}

func NewScrapeRecordService(path string) ScrapeRecordServiceImpl {
	return &ScrapeRecordService{path: path}
}

func (s *ScrapeRecordService) RecordSuccess(url string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(url + "\n")
	return err
}

func (s *ScrapeRecordService) ScrapedURLs() (map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	f, err := os.Open(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			out[line] = true
		}
	}
	return out, scanner.Err()
}
