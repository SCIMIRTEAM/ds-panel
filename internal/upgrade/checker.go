package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/platform"
)

const maxReleasesJSONBytes = 2 << 20 // 2 MiB

// ValidateSourceURL validates an update source URL using the SSRF-hardened
// platform outbound endpoint policy. In production (allowLocalTest == false),
// only HTTPS non-private public hosts are permitted.
func ValidateSourceURL(rawURL string, allowLocalTest bool) (endpoint platform.EndpointPolicy, reqPath string, err error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return platform.EndpointPolicy{}, "", ErrInvalidSettings
	}
	env := "production"
	if allowLocalTest {
		env = "demo"
	}
	ep := platform.EndpointPolicy{
		ID:         "upgrade-source",
		BaseURL:    u.Scheme + "://" + u.Host,
		Status:     "enabled",
		AllowLocal: allowLocalTest && isLoopbackHost(u.Hostname()),
	}
	if _, err := platform.ValidateEndpointPolicy(ep, env); err != nil {
		return platform.EndpointPolicy{}, "", err
	}
	p := u.Path
	if p == "" {
		p = "/"
	}
	return ep, p, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (m *Manager) outboundProxy() *platform.OutboundProxy {
	if m.cfg.Proxy != nil {
		return m.cfg.Proxy
	}
	env := "production"
	if m.cfg.AllowLocalTest {
		env = "demo"
	}
	return &platform.OutboundProxy{
		Environment:      env,
		MaxResponseBytes: maxReleasesJSONBytes,
		DefaultTimeout:   15 * time.Second,
		MaxConcurrency:   4,
	}
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	Assets      []struct {
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func expectedAssetNames(tag, targetOS, targetArch string) []string {
	noV := StripV(tag)
	ext := ".tar.gz"
	if targetOS == "windows" {
		ext = ".zip"
	}
	names := []string{
		fmt.Sprintf("ds-panel_%s_%s_%s%s", noV, targetOS, targetArch, ext),
	}
	if tag != noV {
		names = append(names, fmt.Sprintf("ds-panel_%s_%s_%s%s", tag, targetOS, targetArch, ext))
	}
	return names
}

func findReleaseAssets(r CachedRelease, targetOS, targetArch string) (archive, checksums, signature *ReleaseAsset) {
	wantArchives := expectedAssetNames(r.Tag, targetOS, targetArch)
	for i := range r.Assets {
		a := &r.Assets[i]
		switch a.Name {
		case "checksums.txt":
			checksums = a
		case "checksums.txt.sig":
			signature = a
		default:
			if archive == nil && slices.Contains(wantArchives, a.Name) {
				archive = a
			}
		}
	}
	return archive, checksums, signature
}

// Check queries the configured release source (or cache) and returns the
// filtered release list along with latest update status.
func (m *Manager) Check(ctx context.Context, force bool) (CheckResult, error) {
	settings := m.LoadSettings()
	if !settings.Enabled {
		if force {
			return CheckResult{Disabled: true, Releases: []ReleaseInfo{}}, ErrCheckDisabled
		}
		return CheckResult{Disabled: true, Releases: []ReleaseInfo{}}, nil
	}

	now := m.now()
	cache, hasCache := m.loadCache()
	sameSource := hasCache && cache.SourceURL == settings.SourceURL

	if !force && sameSource && !cache.FetchedAt.IsZero() && now.Sub(cache.FetchedAt) < m.cacheTTL() {
		return m.buildCheckResult(cache, settings.Channel, true), nil
	}

	if sameSource && !cache.RateLimitUntil.IsZero() && now.Before(cache.RateLimitUntil) {
		if force {
			res := m.buildCheckResult(cache, settings.Channel, true)
			res.Error = "rate_limited"
			return res, ErrRateLimited
		}
		res := m.buildCheckResult(cache, settings.Channel, true)
		res.Error = "rate_limited"
		return res, nil
	}

	if force && sameSource && !cache.FetchedAt.IsZero() && m.minCheckInterval() > 0 && now.Sub(cache.FetchedAt) < m.minCheckInterval() {
		res := m.buildCheckResult(cache, settings.Channel, true)
		res.Error = "rate_limited"
		return res, ErrRateLimited
	}

	ep, reqPath, err := ValidateSourceURL(settings.SourceURL, m.cfg.AllowLocalTest)
	if err != nil {
		return CheckResult{Releases: []ReleaseInfo{}, Error: err.Error()}, err
	}

	headers := map[string]string{
		"Accept":     "application/vnd.github+json",
		"User-Agent": "DS-Panel/" + m.currentVersion(),
	}
	if sameSource && cache.ETag != "" {
		headers["If-None-Match"] = cache.ETag
	}

	resp, err := m.outboundProxy().Do(ctx, platform.OutboundRequest{
		Endpoint: ep,
		Method:   http.MethodGet,
		Path:     reqPath,
		Headers:  headers,
		Timeout:  15 * time.Second,
	})
	if err != nil {
		if sameSource && !force {
			res := m.buildCheckResult(cache, settings.Channel, true)
			res.Error = "source_unavailable"
			return res, nil
		}
		if errors.Is(err, platform.ErrSSRFBlocked) || errors.Is(err, platform.ErrLocalForbidden) {
			return CheckResult{Releases: []ReleaseInfo{}, Error: err.Error()}, err
		}
		return CheckResult{Releases: []ReleaseInfo{}, Error: "source_unavailable"}, ErrSourceUnavailable
	}

	// Respect GitHub / HTTP rate limit headers.
	updateRateLimit(&cache, resp.Headers, now)

	if resp.StatusCode == http.StatusNotModified && sameSource {
		cache.FetchedAt = now
		_ = m.saveCache(cache)
		return m.buildCheckResult(cache, settings.Channel, false), nil
	}

	if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && resp.Headers.Get("X-RateLimit-Remaining") == "0") {
		if cache.RateLimitUntil.IsZero() || !now.Before(cache.RateLimitUntil) {
			cache.RateLimitUntil = now.Add(time.Minute)
		}
		cache.SourceURL = settings.SourceURL
		_ = m.saveCache(cache)
		if sameSource && !force {
			res := m.buildCheckResult(cache, settings.Channel, true)
			res.Error = "rate_limited"
			return res, nil
		}
		return CheckResult{Releases: []ReleaseInfo{}, Error: "rate_limited"}, ErrRateLimited
	}

	if resp.StatusCode != http.StatusOK {
		if sameSource && !force {
			res := m.buildCheckResult(cache, settings.Channel, true)
			res.Error = "source_unavailable"
			return res, nil
		}
		return CheckResult{Releases: []ReleaseInfo{}, Error: "source_unavailable"}, ErrSourceUnavailable
	}

	var rawReleases []githubRelease
	if err := json.Unmarshal(resp.Body, &rawReleases); err != nil {
		return CheckResult{Releases: []ReleaseInfo{}, Error: "source_unavailable"}, ErrSourceUnavailable
	}

	cachedList := make([]CachedRelease, 0, len(rawReleases))
	for _, rr := range rawReleases {
		if rr.Draft || strings.TrimSpace(rr.TagName) == "" {
			continue
		}
		if _, err := ParseVersion(rr.TagName); err != nil {
			continue
		}
		pubTime, _ := time.Parse(time.RFC3339, rr.PublishedAt)
		body := rr.Body
		if len(body) > MaxReleaseNotesBytes {
			body = body[:MaxReleaseNotesBytes]
		}
		assets := make([]ReleaseAsset, 0, len(rr.Assets))
		for _, a := range rr.Assets {
			if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.BrowserDownloadURL) == "" {
				continue
			}
			assets = append(assets, ReleaseAsset{
				Name:        a.Name,
				Size:        a.Size,
				DownloadURL: a.BrowserDownloadURL,
			})
		}
		name := strings.TrimSpace(rr.Name)
		if name == "" {
			name = rr.TagName
		}
		htmlURL := ""
		if safe, ok := SafeReleaseLink(rr.HTMLURL); ok {
			htmlURL = safe
		}
		cachedList = append(cachedList, CachedRelease{
			Tag:         rr.TagName,
			Name:        name,
			Body:        body,
			Prerelease:  rr.Prerelease,
			PublishedAt: pubTime,
			HTMLURL:     htmlURL,
			Assets:      assets,
		})
	}

	newCache := Cache{
		SourceURL:          settings.SourceURL,
		FetchedAt:          now,
		ETag:               resp.Headers.Get("ETag"),
		RateLimitRemaining: cache.RateLimitRemaining,
		RateLimitUntil:     cache.RateLimitUntil,
		Releases:           cachedList,
	}
	_ = m.saveCache(newCache)
	return m.buildCheckResult(newCache, settings.Channel, false), nil
}

func updateRateLimit(cache *Cache, headers http.Header, now time.Time) {
	if ra := strings.TrimSpace(headers.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
			if secs > 3600 {
				secs = 3600
			}
			cache.RateLimitUntil = now.Add(time.Duration(secs) * time.Second)
		}
	}
	if rem := strings.TrimSpace(headers.Get("X-RateLimit-Remaining")); rem != "" {
		if n, err := strconv.Atoi(rem); err == nil {
			cache.RateLimitRemaining = n
			if n == 0 {
				if reset := strings.TrimSpace(headers.Get("X-RateLimit-Reset")); reset != "" {
					if ts, err := strconv.ParseInt(reset, 10, 64); err == nil {
						until := time.Unix(ts, 0).UTC()
						if until.After(now) && until.Before(now.Add(2*time.Hour)) {
							cache.RateLimitUntil = until
						}
					}
				}
			}
		}
	}
}

func (m *Manager) buildCheckResult(cache Cache, channel string, cached bool) CheckResult {
	curVer := m.currentVersion()
	curSemver, curErr := ParseVersion(curVer)
	curValid := curErr == nil
	targetOS, targetArch := m.platform()

	type sortable struct {
		sv   Semver
		info ReleaseInfo
	}
	items := make([]sortable, 0, len(cache.Releases))
	for _, r := range cache.Releases {
		sv, err := ParseVersion(r.Tag)
		if err != nil {
			continue
		}
		isPre := r.Prerelease || sv.IsPrerelease()
		if channel == ChannelStable && isPre {
			continue
		}
		archive, checksums, sig := findReleaseAssets(r, targetOS, targetArch)
		info := ReleaseInfo{
			Tag:          r.Tag,
			Version:      StripV(r.Tag),
			Name:         r.Name,
			Body:         r.Body,
			Blocks:       ParseReleaseNotes(r.Body),
			Prerelease:   isPre,
			PublishedAt:  r.PublishedAt,
			HTMLURL:      r.HTMLURL,
			HasAsset:     archive != nil,
			HasChecksums: checksums != nil,
			HasSignature: sig != nil,
		}
		if archive != nil {
			info.AssetName = archive.Name
			info.AssetSize = archive.Size
		}
		if curValid {
			cmpOrder := CompareSemver(sv, curSemver)
			info.IsCurrent = cmpOrder == 0
			info.IsDowngrade = cmpOrder < 0
		}
		items = append(items, sortable{sv: sv, info: info})
	}

	slices.SortFunc(items, func(a, b sortable) int {
		return CompareSemver(b.sv, a.sv) // descending
	})

	releases := make([]ReleaseInfo, 0, len(items))
	for _, it := range items {
		releases = append(releases, it.info)
	}

	res := CheckResult{
		Cached:   cached,
		Releases: releases,
	}
	if !cache.FetchedAt.IsZero() {
		t := cache.FetchedAt
		res.CheckedAt = &t
	}
	if len(releases) > 0 {
		latest := releases[0]
		res.Latest = &latest
		if !curValid {
			res.HasUpdate = true
		} else {
			res.HasUpdate = CompareSemver(items[0].sv, curSemver) > 0
		}
	}
	return res
}

func (m *Manager) findCachedRelease(ctx context.Context, targetVersion string) (CachedRelease, error) {
	settings := m.LoadSettings()
	wantNoV := StripV(targetVersion)

	search := func(list []CachedRelease) (CachedRelease, bool) {
		for _, r := range list {
			if StripV(r.Tag) == wantNoV {
				return r, true
			}
		}
		return CachedRelease{}, false
	}

	if cache, ok := m.loadCache(); ok && cache.SourceURL == settings.SourceURL {
		if r, found := search(cache.Releases); found {
			return r, nil
		}
	}
	// Refresh once from source if not in cache.
	if _, err := m.Check(ctx, true); err != nil && !errors.Is(err, ErrRateLimited) {
		return CachedRelease{}, err
	}
	if cache, ok := m.loadCache(); ok && cache.SourceURL == settings.SourceURL {
		if r, found := search(cache.Releases); found {
			return r, nil
		}
	}
	return CachedRelease{}, ErrReleaseNotFound
}
