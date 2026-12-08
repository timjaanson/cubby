// Package config loads the server's TOML config, fills in defaults, and
// finds the data directory.
package config

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/timjaanson/cubby/internal/names"
)

// Size is a byte count written like "64KB" in config.
type Size int64

func (s *Size) UnmarshalText(b []byte) error {
	n, err := parseSize(string(b))
	*s = Size(n)
	return err
}

// Duration is written like "30d", "12h" or "90s" in config.
type Duration time.Duration

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := ParseDuration(string(b))
	*d = Duration(v)
	return err
}

func parseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suf string
		m   int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(s, u.suf) {
			s, mult = strings.TrimSpace(strings.TrimSuffix(s, u.suf)), u.m
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("bad size %q", s)
	}
	return n * mult, nil
}

// TTL reads a duration from a JSON body: whole seconds, or a string like
// "90s", "1h30m" or "14d". Zero and negative durations are refused.
func TTL(raw json.RawMessage) (time.Duration, error) {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		if n <= 0 {
			return 0, fmt.Errorf("a duration is positive")
		}
		return time.Duration(n) * time.Second, nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return 0, fmt.Errorf(`a duration is seconds or a string like "90s", "1h30m" or "14d"`)
	}
	return ParseDuration(s)
}

// durationRe is Go's duration syntax with days and whole numbers only,
// largest unit first: "90s", "10m", "1h30m", "14d", "1d12h".
var durationRe = regexp.MustCompile(`^(?:(\d{1,9})d)?(?:(\d{1,9})h)?(?:(\d{1,9})m)?(?:(\d{1,9})s)?$`)

// ParseDuration reads whole seconds ("3600") or durationRe's form.
func ParseDuration(s string) (time.Duration, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && len(s) <= 12 {
		if n <= 0 {
			return 0, fmt.Errorf("a duration is positive")
		}
		return time.Duration(n) * time.Second, nil
	}
	m := durationRe.FindStringSubmatch(s)
	if s == "" || m == nil {
		return 0, fmt.Errorf(`%q isn't a duration: give seconds or a string like "90s", "1h30m" or "14d"`, s)
	}
	var d time.Duration
	for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second} {
		n, _ := strconv.ParseInt(m[i+1], 10, 64)
		d += time.Duration(n) * unit
	}
	if d <= 0 {
		return 0, fmt.Errorf("a duration is positive")
	}
	return d, nil
}

type PinnedSpace struct {
	MaxBytes        Size `toml:"max_bytes"`
	MaxValueSize    Size `toml:"max_value_size"`
	MaxKeys         int  `toml:"max_keys"`
	MaxSeriesPoints int  `toml:"max_series_points"`
}

type Config struct {
	Server struct {
		Listen         string   `toml:"listen"`
		DataDir        string   `toml:"data_dir"`
		TrustedProxies []string `toml:"trusted_proxies"`
		RateLimits     *bool    `toml:"rate_limits"`
		PublicURL      string   `toml:"public_url"`
		// Create says who may create spaces: "creators" (default) is visitors
		// the operator made creators, "anyone" is anyone.
		Create string `toml:"create"`
		// Sites turns on static sites under /s/{space}/.
		Sites bool `toml:"sites"`
	} `toml:"server"`
	Retention struct {
		VisitorIdleTTL      Duration `toml:"visitor_idle_ttl"`
		EmptyVisitorIdleTTL Duration `toml:"empty_visitor_idle_ttl"`
		SpaceIdleTTL        Duration `toml:"space_idle_ttl"`
		TombstoneTTL        Duration `toml:"tombstone_ttl"`
	} `toml:"retention"`
	Limits struct {
		WritesPerMinute        int `toml:"writes_per_minute"`
		WriteBurst             int `toml:"write_burst"`
		WritesPerIPPerMinute   int `toml:"writes_per_ip_per_minute"`
		ReadsPerIPPerMinute    int `toml:"reads_per_ip_per_minute"`
		VisitorsPerIPPerHour   int `toml:"visitors_per_ip_per_hour"`
		SpacesPerVisitorPerDay int `toml:"spaces_per_visitor_per_day"`
		SpacesPerIPPerDay      int `toml:"spaces_per_ip_per_day"`
		MissesPerIPPerHour     int `toml:"misses_per_ip_per_hour"`
		WatchesPerIP           int `toml:"watches_per_ip"`
		WatchesTotal           int `toml:"watches_total"`
		TTLMinSeconds          int `toml:"ttl_min_seconds"`
		TTLMaxSeconds          int `toml:"ttl_max_seconds"`
		PulsesPerSecond        int `toml:"pulses_per_second"`
		PulseBurst             int `toml:"pulse_burst"`
		PulsesPerIPPerSecond   int `toml:"pulses_per_ip_per_second"`

		MaxValueSize    Size `toml:"max_value_size"`
		MaxPointSize    Size `toml:"max_point_size"`
		MaxSeriesPoints int  `toml:"max_series_points"`
		MaxVisitorBytes Size `toml:"max_visitor_bytes"`
		MaxSpaceBytes   Size `toml:"max_space_bytes"`
		MaxSpaceKeys    int  `toml:"max_space_keys"`
		MaxTotalBytes   Size `toml:"max_total_bytes"`
		MaxSpaces       int  `toml:"max_spaces"`
		// Growth of stored data per IP per day. Rewrites that don't grow
		// anything are free.
		StoredBytesPerIPPerDay Size `toml:"stored_bytes_per_ip_per_day"`
		MaxPulseSize           Size `toml:"max_pulse_size"`
		MaxSiteBytes           Size `toml:"max_site_bytes"`
		MaxSiteFiles           int  `toml:"max_site_files"`
	} `toml:"limits"`
	Spaces map[string]PinnedSpace `toml:"spaces"`

	Trusted []netip.Prefix `toml:"-"` // parsed from Server.TrustedProxies
}

func Default() *Config {
	c := &Config{}
	c.Server.Listen = DefaultListen
	c.Server.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	c.Server.Create = CreateCreators
	c.Server.Sites = true
	c.Retention.VisitorIdleTTL = Duration(400 * 24 * time.Hour)
	c.Retention.EmptyVisitorIdleTTL = Duration(30 * 24 * time.Hour)
	c.Retention.SpaceIdleTTL = Duration(400 * 24 * time.Hour)
	c.Retention.TombstoneTTL = Duration(7 * 24 * time.Hour)
	c.Limits.MaxValueSize = 512 << 10
	c.Limits.MaxPointSize = 4 << 10
	c.Limits.MaxSeriesPoints = 1_000_000
	c.Limits.MaxVisitorBytes = 25 << 20
	c.Limits.MaxSpaceBytes = 100 << 20
	c.Limits.MaxSpaceKeys = 100000
	c.Limits.MaxTotalBytes = 5 << 30
	c.Limits.MaxSpaces = 1000
	c.Limits.WritesPerMinute = 120
	c.Limits.WriteBurst = 30
	c.Limits.WritesPerIPPerMinute = 300
	c.Limits.ReadsPerIPPerMinute = 1200
	c.Limits.StoredBytesPerIPPerDay = 1 << 30
	c.Limits.VisitorsPerIPPerHour = 100
	c.Limits.SpacesPerVisitorPerDay = 20
	c.Limits.SpacesPerIPPerDay = 50
	c.Limits.MissesPerIPPerHour = 30
	c.Limits.WatchesPerIP = 50
	c.Limits.WatchesTotal = 1000
	c.Limits.TTLMinSeconds = 5
	c.Limits.TTLMaxSeconds = 400 * 24 * 3600
	c.Limits.PulsesPerSecond = 60
	c.Limits.PulseBurst = 120
	c.Limits.PulsesPerIPPerSecond = 300
	c.Limits.MaxPulseSize = 4 << 10
	c.Limits.MaxSiteBytes = 500 << 20
	c.Limits.MaxSiteFiles = 10000
	return c
}

// Load reads an optional TOML file over the defaults. Missing values keep
// their defaults. Flags and environment variables are applied by the caller,
// on top of what this returns.
func Load(path string) (*Config, error) {
	c := Default()
	if path != "" {
		md, err := toml.DecodeFile(path, c)
		if err != nil {
			return nil, fmt.Errorf("config %s: %w", path, err)
		}
		if un := md.Undecoded(); len(un) > 0 {
			return nil, fmt.Errorf("config %s: unknown setting %s", path, un[0])
		}
	}
	if l, err := ListenAddr(c.Server.Listen); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	} else {
		c.Server.Listen = l
	}
	if u := c.Server.PublicURL; u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || strings.Trim(pu.Path, "/") != "" || pu.RawQuery != "" {
			return nil, fmt.Errorf("config %s: public_url is the server's origin, like \"https://cubby.example.com\"", path)
		}
		c.Server.PublicURL = pu.Scheme + "://" + pu.Host
	}
	for _, p := range c.Server.TrustedProxies {
		if !strings.Contains(p, "/") {
			if strings.Contains(p, ":") {
				p += "/128"
			} else {
				p += "/32"
			}
		}
		pfx, err := netip.ParsePrefix(p)
		if err != nil {
			return nil, fmt.Errorf("trusted_proxies: %w", err)
		}
		c.Trusted = append(c.Trusted, pfx)
	}
	if c.Server.Create != CreateCreators && c.Server.Create != CreateAnyone {
		return nil, fmt.Errorf("config %s: create is \"creators\" or \"anyone\"", path)
	}
	if c.Limits.MaxPointSize < 1 || c.Limits.MaxSeriesPoints < 1 {
		return nil, fmt.Errorf("config %s: max_point_size and max_series_points must be positive", path)
	}
	if c.Limits.WritesPerMinute < 1 {
		return nil, fmt.Errorf("writes_per_minute must be positive")
	}
	if c.Limits.WriteBurst < 1 {
		return nil, fmt.Errorf("write_burst must be positive")
	}
	if c.Limits.WritesPerIPPerMinute < 1 {
		return nil, fmt.Errorf("writes_per_ip_per_minute must be positive")
	}
	if c.Limits.ReadsPerIPPerMinute < 1 {
		return nil, fmt.Errorf("reads_per_ip_per_minute must be positive")
	}
	if c.Limits.StoredBytesPerIPPerDay < 1 {
		return nil, fmt.Errorf("stored_bytes_per_ip_per_day must be positive")
	}
	if c.Limits.MaxValueSize < 1 || c.Limits.MaxValueSize > MaxValueCap {
		return nil, fmt.Errorf("max_value_size must be 1 byte to 4MB")
	}
	for name, p := range c.Spaces {
		if p.MaxValueSize > MaxValueCap {
			return nil, fmt.Errorf("pinned space %s: max_value_size must be at most 4MB", name)
		}
	}
	if c.Limits.VisitorsPerIPPerHour < 1 {
		return nil, fmt.Errorf("visitors_per_ip_per_hour must be positive")
	}
	if c.Limits.SpacesPerVisitorPerDay < 1 {
		return nil, fmt.Errorf("spaces_per_visitor_per_day must be positive")
	}
	if c.Limits.SpacesPerIPPerDay < 1 {
		return nil, fmt.Errorf("spaces_per_ip_per_day must be positive")
	}
	if c.Limits.MissesPerIPPerHour < 1 {
		return nil, fmt.Errorf("misses_per_ip_per_hour must be positive")
	}
	if c.Limits.PulsesPerSecond < 1 || c.Limits.PulseBurst < 1 || c.Limits.PulsesPerIPPerSecond < 1 || c.Limits.MaxPulseSize < 1 {
		return nil, fmt.Errorf("pulses_per_second, pulse_burst, pulses_per_ip_per_second and max_pulse_size must be positive")
	}
	if c.Limits.MaxSiteBytes < 1 || c.Limits.MaxSiteFiles < 1 {
		return nil, fmt.Errorf("max_site_bytes and max_site_files must be positive")
	}
	if c.Limits.WatchesPerIP < 1 {
		return nil, fmt.Errorf("watches_per_ip must be positive")
	}
	if c.Limits.WatchesTotal < 1 {
		return nil, fmt.Errorf("watches_total must be positive")
	}
	if c.Limits.TTLMinSeconds < 1 {
		return nil, fmt.Errorf("ttl_min_seconds must be positive")
	}
	if c.Limits.TTLMaxSeconds < 1 {
		return nil, fmt.Errorf("ttl_max_seconds must be positive")
	}
	if c.Limits.TTLMaxSeconds < c.Limits.TTLMinSeconds || c.Limits.TTLMaxSeconds > 315360000 {
		return nil, fmt.Errorf("ttl bounds must be ordered and at most 10 years")
	}
	for name := range c.Spaces {
		if !names.ValidSpace(name) {
			return nil, fmt.Errorf("config: pinned space %q is not a valid name (16 to 63 lowercase letters, digits and single hyphens)", name)
		}
	}
	return c, nil
}

const (
	CreateCreators = "creators"
	CreateAnyone   = "anyone"
)

// CreatorsOnly: creating a space needs a visitor the operator made a
// creator (cubby admin creator, or an enrollment code).
func (c *Config) CreatorsOnly() bool { return c.Server.Create != CreateAnyone }

func (c *Config) RateLimitsOn() bool {
	return c.Server.RateLimits == nil || *c.Server.RateLimits
}

// MaxValueCap bounds max_value_size, in [limits] and for pinned spaces.
const MaxValueCap = 4 << 20

// LargestValue is the largest value any space on this server accepts.
func (c *Config) LargestValue() int64 {
	n := int64(c.Limits.MaxValueSize)
	for _, p := range c.Spaces {
		n = max(n, int64(p.MaxValueSize))
	}
	return n
}

// limitsFor returns the value size, byte and key limits for a space.
func (c *Config) LimitsFor(space string) (maxValue, maxBytes int64, maxKeys int) {
	maxValue, maxBytes, maxKeys = int64(c.Limits.MaxValueSize), int64(c.Limits.MaxSpaceBytes), c.Limits.MaxSpaceKeys
	if p, ok := c.Spaces[space]; ok {
		if p.MaxValueSize > 0 {
			maxValue = int64(p.MaxValueSize)
		}
		if p.MaxBytes > 0 {
			maxBytes = int64(p.MaxBytes)
		}
		if p.MaxKeys > 0 {
			maxKeys = p.MaxKeys
		}
	}
	return
}

// seriesLimitsFor returns the point size and points-per-series limits.
func (c *Config) SeriesLimitsFor(space string) (maxPoint int64, maxPoints int) {
	maxPoint, maxPoints = int64(c.Limits.MaxPointSize), c.Limits.MaxSeriesPoints
	if p, ok := c.Spaces[space]; ok && p.MaxSeriesPoints > 0 {
		maxPoints = p.MaxSeriesPoints
	}
	return
}

func (c *Config) Pinned(space string) bool {
	_, ok := c.Spaces[space]
	return ok
}
