package sqldb

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/SomtoJF/iris-api/model"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestJobSearchPersistence(t *testing.T) {
	dsn := os.Getenv("IRIS_JOB_SEARCH_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("IRIS_JOB_SEARCH_TEST_DATABASE_URL is unset")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()

	var userID, otherUserID, companyID uint
	suffix := uuid.NewString()
	for _, id := range []*uint{&userID, &otherUserID} {
		if err := tx.Raw(`INSERT INTO "user" DEFAULT VALUES RETURNING id_user`).Scan(id).Error; err != nil {
			t.Fatal(err)
		}
	}
	employer := "Job Search Test " + suffix
	domain := suffix + ".example"
	if err := tx.Raw("INSERT INTO company (company_name, domain, research_expiry) VALUES (?, ?, ?) RETURNING id_company",
		employer, domain, time.Now().Add(time.Hour)).Scan(&companyID).Error; err != nil {
		t.Fatal(err)
	}
	alias := "verified alias " + suffix
	if err := tx.Exec("INSERT INTO company_alias (id_company, alias) VALUES (?, ?)", companyID, alias).Error; err != nil {
		t.Fatal(err)
	}
	a := NewActivities(tx)
	input := SaveJobSearchInput{
		TrackStatus: true, RunID: uuid.New(), UserID: userID, Location: "NG", SearchText: "engineer", DateCutoff: "w", StartedAt: time.Now().UTC(),
		Jobs: []JobSearchPosting{
			{URL: "https://example.test/1", Title: "Engineer 1", CompanyName: alias, IndexedSnippet: "Original snippet", DatePosted: "2026-12-22"},
			{URL: "https://example.test/2", Title: "Engineer 2", CompanyName: "unresolved", IndexedSnippet: "Remote", LocationUnverified: true},
		},
	}
	ctx := context.Background()
	run := model.JobSearchRun{
		IdExternal: input.RunID, UserID: userID, Status: model.JobSearchRunStatusProcessing,
		SearchText: input.SearchText, Location: input.Location,
	}
	if err := tx.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	jobs, err := a.SaveJobSearch(ctx, input)
	if err != nil || len(jobs) != 2 || jobs[0].CompanyDomain != domain || jobs[1].CompanyDomain != "" ||
		jobs[0].IndexedSnippet != "Original snippet" || jobs[0].DatePosted != "2026-12-22" || !jobs[1].LocationUnverified {
		t.Fatalf("save returned %+v, error %v", jobs, err)
	}
	if err := tx.Take(&run, run.IdJobSearchRun).Error; err != nil || run.Status != model.JobSearchRunStatusCompleted {
		t.Fatalf("saving results did not complete the search: %+v, %v", run, err)
	}
	if err := a.FailJobSearch(ctx, input.RunID, userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Take(&run, run.IdJobSearchRun).Error; err != nil || run.Status != model.JobSearchRunStatusCompleted {
		t.Fatalf("completed run was overwritten: %+v, %v", run, err)
	}
	failed := model.JobSearchRun{
		IdExternal: uuid.New(), UserID: userID, Status: model.JobSearchRunStatusProcessing,
		SearchText: "failed search", Location: "NG",
	}
	if err := tx.Create(&failed).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.FailJobSearch(ctx, failed.IdExternal, userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Take(&failed, failed.IdJobSearchRun).Error; err != nil || failed.Status != model.JobSearchRunStatusFailed {
		t.Fatalf("processing run was not failed: %+v, %v", failed, err)
	}
	link := LinkJobSearchCompanyInput{RunID: input.RunID, UserID: otherUserID, CompanyID: companyID, JobIDs: []uint{jobs[1].ID}}
	if err := a.LinkJobSearchCompany(ctx, link); err != nil {
		t.Fatal(err)
	}
	var unowned model.JobSearchResult
	if err := tx.Take(&unowned, jobs[1].ID).Error; err != nil || unowned.CompanyID != nil {
		t.Fatalf("cross-user employer link: %+v, error %v", unowned, err)
	}
	link.UserID = userID
	for range 2 {
		if err := a.LinkJobSearchCompany(ctx, link); err != nil {
			t.Fatal(err)
		}
	}
	input.Jobs = nil
	saved, err := a.SaveJobSearch(ctx, input)
	if err != nil || len(saved) != 2 || saved[0].ID != jobs[0].ID || saved[1].CompanyDomain != domain {
		t.Fatalf("retry returned %+v, error %v", saved, err)
	}
}
