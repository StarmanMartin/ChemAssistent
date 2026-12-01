package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestReadOnlyReason(t *testing.T) {
	ctx := context.Background()
	yes := ReadOnlyFunc(func(context.Context, string) (bool, string, error) { return true, "", nil })
	no := ReadOnlyFunc(func(context.Context, string) (bool, string, error) { return false, "it calls save()", nil })
	silent := ReadOnlyFunc(func(context.Context, string) (bool, string, error) { return false, "", nil })
	broken := ReadOnlyFunc(func(context.Context, string) (bool, string, error) { return true, "", errors.New("no kernel") })
	cancelled := ReadOnlyFunc(func(context.Context, string) (bool, string, error) { return true, "", context.Canceled })
	if ok, why := ReadOnlyReason(ctx, yes, "x"); !ok || why != "" {
		t.Fatal(ok, why)
	}
	if ok, why := ReadOnlyReason(ctx, no, "x"); ok || why != "it calls save()" {
		t.Fatal(ok, why)
	}
	if ok, why := ReadOnlyReason(ctx, silent, "x"); ok || why == "" {
		t.Fatal(ok, why)
	}
	// an error is never "read-only", whatever ok says
	if ok, why := ReadOnlyReason(ctx, broken, "x"); ok || !strings.Contains(why, "no kernel") {
		t.Fatal(ok, why)
	}
	if ok, why := ReadOnlyReason(ctx, cancelled, "x"); ok || !strings.Contains(why, "cancelled") {
		t.Fatal(ok, why)
	}
	if ok, why := ReadOnlyReason(ctx, nil, "x"); ok || why == "" {
		t.Fatal(ok, why)
	}
}
