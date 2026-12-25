//go:build release_check

package model

import (
	"testing"
	"time"
)

func TestCatalogFreshnessForRelease(t *testing.T) {
	if err := CheckCatalogFreshness(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}
