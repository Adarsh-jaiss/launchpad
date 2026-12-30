package models

import (
	"context"
	"fmt"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/database"
)

type TrackedRepo struct {
	ID           int64
	UserID       int64
	RepoID       int64
	RepoOwner    string
	RepoName     string
	RepoFullName string
	AddedAt      time.Time
}

type TrackedRepoStore struct {
	pool database.Pool
}

func NewTrackedRepoStore(pool database.Pool) *TrackedRepoStore {
	return &TrackedRepoStore{pool: pool}
}

// AddMany inserts a reviewed set atomically. Reconnecting an existing ID keeps
// the original sync cursor and connection ID used by pending actions.
func (s *TrackedRepoStore) AddMany(ctx context.Context, userID int64, repos []TrackedRepo) error {
	ids := make([]int64, len(repos))
	owners, names := make([]string, len(repos)), make([]string, len(repos))
	for i, r := range repos {
		ids[i], owners[i], names[i] = r.RepoID, r.RepoOwner, r.RepoName
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO tracked_repos(user_id,github_repo_id,repo_owner,repo_name,repo_full_name)
 SELECT $1,r.id,r.owner_login,r.name,r.owner_login||'/'||r.name
 FROM unnest($2::bigint[],$3::text[],$4::text[]) AS r(id,owner_login,name)
 ON CONFLICT (user_id,github_repo_id) DO NOTHING`, userID, ids, owners, names)
	return err
}

func (s *TrackedRepoStore) Add(ctx context.Context, userID, repoID int64, owner, name string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO tracked_repos (user_id, repo_owner, repo_name, repo_full_name,github_repo_id)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id, github_repo_id) DO NOTHING
	`, userID, owner, name, owner+"/"+name, repoID)
	if err != nil {
		return fmt.Errorf("track repo: %w", err)
	}
	return nil
}

func (s *TrackedRepoStore) Remove(ctx context.Context, userID, repoID int64) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM tracked_repos WHERE user_id = $1 AND github_repo_id = $2
	`, userID, repoID)
	if err != nil {
		return fmt.Errorf("untrack repo: %w", err)
	}
	return nil
}

func (s *TrackedRepoStore) ListByUser(ctx context.Context, userID int64) ([]TrackedRepo, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, repo_owner, repo_name, repo_full_name, added_at,github_repo_id
		FROM tracked_repos WHERE user_id = $1 AND github_repo_id IS NOT NULL ORDER BY added_at DESC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list tracked repos: %w", err)
	}
	defer rows.Close()

	var repos []TrackedRepo
	for rows.Next() {
		var r TrackedRepo
		if err := rows.Scan(&r.ID, &r.UserID, &r.RepoOwner, &r.RepoName, &r.RepoFullName, &r.AddedAt, &r.RepoID); err != nil {
			return nil, fmt.Errorf("scan tracked repo: %w", err)
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

func (s *TrackedRepoStore) IsTracked(ctx context.Context, userID, repoID int64) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM tracked_repos WHERE user_id = $1 AND github_repo_id = $2)
	`, userID, repoID).Scan(&exists)
	return exists, err
}
