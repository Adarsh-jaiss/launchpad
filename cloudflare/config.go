// Package cloudflare contains the portable Workers and Containers deployment kit.
package cloudflare

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const MaxVariables = 32

type Project struct {
	// Only the names of managed secrets may be included in a dispatch.
	Variables []string  `json:"variables"`
	Name      string    `json:"name"`
	Account   string    `json:"account"`
	Subdomain string    `json:"subdomain"`
	Cache     bool      `json:"cache"`
	Storage   bool      `json:"storage"`
	Services  []Service `json:"services"`
}

type Service struct {
	Directory string `json:"directory"`
	Prefix    string `json:"prefix"`
	Port      int    `json:"port"`
	Health    string `json:"health"`
}

var (
	slug    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,22}[a-z0-9]$`)
	account = regexp.MustCompile(`^[0-9a-f]{32}$`)
	host    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$`)
	dir     = regexp.MustCompile(`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$`)
	route   = regexp.MustCompile(`^/([a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*)?$`)
)

func Slug(name string) string {
	name = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if !slug.MatchString(name) {
		return "staging"
	}
	return name
}

// Parse permits only repository-relative Docker contexts and unambiguous HTTP prefixes.
func Parse(form url.Values, repo int64) (Project, error) {
	p := Project{Account: form.Get("account"), Storage: form.Get("storage") == "on", Cache: form.Get("cache") == "on"}
	if !slug.MatchString(form.Get("project")) || !account.MatchString(p.Account) || repo <= 0 {
		return p, errors.New("check the account ID and project name")
	}
	p.Name = "lp-" + strconv.FormatInt(repo, 10) + "-" + form.Get("project")
	n := len(form["directory"])
	if n < 1 || n > 6 || len(form["prefix"]) != n || len(form["health"]) != n || len(form["port"]) != n {
		return p, errors.New("configure one to six services")
	}
	prefixes := map[string]bool{}
	for i, directory := range form["directory"] {
		port, err := strconv.Atoi(form["port"][i])
		prefix, health := form["prefix"][i], form["health"][i]
		if err != nil || port < 1 || port > 65535 || len(directory) > 120 || directory != "." && !dir.MatchString(directory) || !route.MatchString(prefix) || !route.MatchString(health) || len(prefix) > 96 || len(health) > 96 || prefixes[prefix] || i == 0 && prefix != "/" || strings.HasPrefix(prefix, "/launchpad-") || p.Storage && (prefix == "/assets" || strings.HasPrefix(prefix, "/assets/")) {
			return p, errors.New("check build paths, unique routes, ports and health paths")
		}
		prefixes[prefix] = true
		p.Services = append(p.Services, Service{directory, prefix, port, health})
	}
	return p, nil
}
