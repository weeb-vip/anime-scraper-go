package scraper

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

// MaxItems matches scraper-api's cap on titles per run.
const MaxItems = 200

// ItemSpec is what the items command queues: one page of any kind with the
// data its handler needs. scraper-api's retry builds these from failed
// items' stored data, so a retried voice actor keeps the names its row is
// keyed on and a retried character keeps the anime it belongs to.
type ItemSpec struct {
	Kind progress.Kind
	Data progress.Data
}

// retryableKinds are the kinds items can run, and the type tag their handler
// dispatch uses ("" = no tag: an anime page).
var retryableKinds = map[progress.Kind]string{
	progress.KindAnime:     "",
	progress.KindCast:      "characters_staff",
	progress.KindEpisodes:  "episodes",
	progress.KindCharacter: "character",
	progress.KindPerson:    "voice_actor",
	progress.KindManga:     "manga",
	progress.KindMangaCast: "manga_characters",
}

func isMalURL(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	return strings.TrimPrefix(u.Hostname(), "www.") == "myanimelist.net"
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ParseItemSpec reads one items argument: a MAL URL, or a JSON object with at
// least a url (and a kind, or a type tag).
func ParseItemSpec(arg string) (ItemSpec, error) {
	trimmed := strings.TrimSpace(arg)
	var data progress.Data
	if strings.HasPrefix(trimmed, "{") {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return ItemSpec{}, fmt.Errorf("not valid JSON: %s", clip(trimmed, 80))
		}
		obj, ok := parsed.(map[string]any)
		if !ok {
			return ItemSpec{}, fmt.Errorf("not an object: %s", clip(trimmed, 80))
		}
		data = progress.Data(obj)
	} else {
		data = progress.URLData(trimmed)
	}

	if !isMalURL(data["url"]) {
		return ItemSpec{}, fmt.Errorf("not a myanimelist.net URL: %s", clip(fmt.Sprint(data["url"]), 80))
	}

	requested, _ := data["kind"].(string)
	delete(data, "kind")
	kind := progress.Kind(requested)
	if _, ok := retryableKinds[kind]; !ok {
		kind = progress.ClassifyItem(data)
	}
	tag, ok := retryableKinds[kind]
	if !ok {
		return ItemSpec{}, fmt.Errorf("cannot run a %s page on its own: %s", kind, data.URL())
	}
	if tag != "" {
		data["type"] = tag
	} else {
		delete(data, "type")
	}
	if (kind == progress.KindCast || kind == progress.KindEpisodes || kind == progress.KindMangaCast) && isEmptyID(data["id"]) {
		return ItemSpec{}, fmt.Errorf("a %s item needs the id of its anime or manga: %s", kind, data.URL())
	}
	return ItemSpec{Kind: kind, Data: data}, nil
}

// isEmptyID is JS's !data.id: missing, null, "", 0 or false.
func isEmptyID(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case float64:
		return x == 0
	case bool:
		return !x
	}
	return false
}
