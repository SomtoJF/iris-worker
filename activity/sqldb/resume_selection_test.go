package sqldb

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestResumeSelectionStorePostgres(t *testing.T) {
	dsn := os.Getenv("IRIS_RESUME_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("IRIS_RESUME_TEST_DATABASE_URL is unset")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { _ = tx.Rollback().Error })

	exec := func(sql string) {
		t.Helper()
		require.NoError(t, tx.Exec(sql).Error)
	}
	exec(`CREATE TEMP TABLE resume (
		id_resume bigint PRIMARY KEY, id_user bigint, content text,
		is_active boolean, created_at timestamp, deleted_at timestamp
	)`)
	exec(`CREATE TEMP TABLE job_application (
		id_job_application bigint PRIMARY KEY, id_user bigint, id_resume bigint,
		updated_at timestamp, deleted_at timestamp
	)`)
	exec(`INSERT INTO resume VALUES
		(1, 8, 'Default', true, now(), NULL),
		(2, 8, 'Match', false, now(), NULL),
		(3, 9, 'Other user', true, now(), NULL),
		(4, 8, 'Deleted', false, now(), now()),
		(5, 8, 'Manual choice', false, now(), NULL)`)
	exec(`INSERT INTO job_application VALUES (41, 8, 1, now(), NULL)`)

	store := NewResumeSelectionStore(tx)
	ctx := context.Background()
	resumes, err := store.ListResumeCandidates(ctx, 8)
	require.NoError(t, err)
	require.Equal(t, []ResumeCandidate{{ID: 1, Content: "Default"}, {ID: 2, Content: "Match"}, {ID: 5, Content: "Manual choice"}}, resumes)

	assign := func(pick, want uint) {
		t.Helper()
		id, err := store.AssignApplicationResume(ctx, 8, 41, 1, pick)
		require.NoError(t, err)
		require.Equal(t, want, id)
		var saved uint
		require.NoError(t, tx.Raw("SELECT id_resume FROM job_application WHERE id_job_application = 41").Scan(&saved).Error)
		require.Equal(t, want, saved)
	}
	assign(3, 1)
	assign(4, 1)
	assign(2, 2)
	assign(2, 2)
	exec("UPDATE job_application SET id_resume = 5 WHERE id_job_application = 41")
	assign(2, 5)
}
