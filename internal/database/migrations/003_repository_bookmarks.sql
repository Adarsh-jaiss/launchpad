-- An old name alone cannot safely identify a repository after a transfer.
-- Keep legacy rows inert until the user chooses a current repository.
ALTER TABLE tracked_repos
    ADD COLUMN github_repo_id bigint CHECK (github_repo_id > 0),
    DROP CONSTRAINT tracked_repos_user_id_repo_owner_repo_name_key,
    ADD UNIQUE (user_id, github_repo_id);
