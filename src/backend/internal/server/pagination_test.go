package server

import "testing"

func TestPaginateUsesOpaqueCursor(t *testing.T) {
	first, err := paginate([]int{1, 2, 3}, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 2 || !first.Page.HasMore || first.Page.NextCursor == "" {
		t.Fatalf("unexpected first page: %#v", first)
	}
	second, err := paginate([]int{1, 2, 3}, 2, first.Page.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.Items[0] != 3 || second.Page.HasMore || second.Page.NextCursor != "" {
		t.Fatalf("unexpected second page: %#v", second)
	}
}

func TestPaginateRejectsInvalidCursorAndLimit(t *testing.T) {
	if _, err := paginate([]int{1}, maxListLimit+1, ""); err == nil {
		t.Fatal("expected invalid limit")
	}
	if _, err := paginate([]int{1}, 1, "not-a-cursor"); err == nil {
		t.Fatal("expected invalid cursor")
	}
}
