package browser

import (
	"context"
	"testing"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	browsertype "github.com/SomtoJF/iris-worker/browser/types"
)

func TestTypeMultipleStopsBeforeNextFieldWhenAutocompleteOpens(t *testing.T) {
	client := &fakeBrowserClient{screenshot: browsertype.Screenshot{TaggedNodes: []browsertype.TaggedNode{{Role: "option"}}}}
	if err := NewActivities(client).TypeMultiple(context.Background(), TypeMultipleInput{
		WorkflowID: "autocomplete",
		Fields: []FieldInput{
			{ElementIndex: 1, Text: "Lagos", Target: &sqldb.BrowserMutationTarget{Role: "textbox", Name: "Location"}},
			{ElementIndex: 2, Text: "Next"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if len(client.typeFields) != 1 {
		t.Fatalf("typed %d fields, want completed prefix only", len(client.typeFields))
	}
}
