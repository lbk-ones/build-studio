package desktop

import (
	"context"
	"encoding/xml"
	"io"
	"strings"
	"time"
)

// AgentReleaseTags supplies suggestions only. The feed can include pre-releases,
// so it must never be used to determine the latest stable desktop or Agent build.
func (s *Service) AgentReleaseTags(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := (releaseProvider{}).get(ctx, ".atom")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return readReleaseTags(resp.Body)
}

func readReleaseTags(r io.Reader) ([]string, error) {
	var feed struct {
		XMLName xml.Name `xml:"feed"`
		Entries []struct {
			Link struct {
				URL string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&feed); err != nil {
		return nil, err
	}
	var tags []string
	for _, entry := range feed.Entries {
		if tag, ok := strings.CutPrefix(entry.Link.URL, releasesPage+"/tag/"); ok && validReleaseTag(tag) {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}
