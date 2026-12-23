package composepage

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"nelvi/internal/store"
)

// TestBrowserFixture compiles the page of src/tools/check-compose-public-browser.mjs,
// which runs the result in a real browser. Without that tool there is nothing to do.
func TestBrowserFixture(t *testing.T) {
	input, output := os.Getenv("NELVI_COMPOSE_PAGE_IN"), os.Getenv("NELVI_COMPOSE_PAGE_OUT")
	if input == "" || output == "" {
		t.Skip("used by check-compose-public-browser.mjs")
	}
	raw, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	var page store.ComposePublishedPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	programs, err := (&Compiler{}).Compile(context.Background(), []store.ComposePublishedPage{page}, store.ComposeTemplates{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, programs[0], 0o600); err != nil {
		t.Fatal(err)
	}
}
