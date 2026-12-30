package handlers

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	gh "github.com/adarsh-jaiss/launchpad/internal/github"
)

func TestRepositoryPagination(t *testing.T) {
	var repos []gh.Repo
	for i := 31; i > 0; i-- {
		name := fmt.Sprintf("web%02d", i)
		date := time.Unix(int64(i), 0)
		repos = append(repos, gh.Repo{ID: int64(i), Name: name, FullName: "acme/" + name, Visibility: "private", PushedAt: &date})
	}
	page, err := repositories(repos, url.Values{})
	if err != nil || len(page.Repos) != 30 || page.Next != "30" {
		t.Fatal("first page", page.Next, err)
	}
	page, err = repositories(repos, url.Values{"cursor": {page.Next}})
	if err != nil || len(page.Repos) != 1 || page.Repos[0].ID != 31 {
		t.Fatal("cursor", err)
	}
	page, err = repositories(repos, url.Values{"q": {"WEB3"}, "visibility": {"private"}, "sort": {"pushed"}})
	if err != nil || len(page.Repos) != 2 || page.Repos[0].ID != 31 {
		t.Fatal("sort", err)
	}
	if _, err := repositories(repos, url.Values{"cursor": {"32"}}); err == nil {
		t.Error("unknown cursor accepted")
	}
}

func TestSelectedReposAreAnExactSubset(t *testing.T) {
	repos := []gh.Repo{{ID: 2, Owner: "new", Name: "app"}, {ID: 3, Owner: "other", Name: "web"}, {ID: 4}}
	batch, err := selectedRepos(repos, []string{"3", "2"})
	if err != nil || len(batch) != 2 || batch[0].RepoID != 3 || batch[1].RepoOwner != "new" {
		t.Fatal("wrong scope", batch, err)
	}
	for _, invalid := range [][]string{nil, {"3", "3"}, {"3", "99"}, {"x"}, {"-1"}} {
		if partial, err := selectedRepos(repos, invalid); err == nil || len(partial) != 0 {
			t.Fatal("unexpected partial connect", invalid)
		}
	}
}
