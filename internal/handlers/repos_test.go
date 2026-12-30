package handlers

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
	"github.com/adarsh-jaiss/launchpad/internal/models"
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

func TestBookmarksRespectIdentity(t *testing.T) {
	user := &auth.ContextUser{Repositories: []gh.Repo{{ID: 5, Name: "new", FullName: "acme/new", Owner: "acme"}, {ID: 7, Name: "old", FullName: "acme/old"}}}
	visible := visibleTracked(user, []models.TrackedRepo{{RepoID: 5, RepoFullName: "acme/old"}, {RepoID: 6, RepoFullName: "acme/old"}})
	if len(visible) != 1 || visible[0].RepoFullName != "acme/new" {
		t.Fatalf("unexpected bookmarks %+v", visible)
	}
}
