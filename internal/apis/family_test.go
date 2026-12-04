// SPDX-FileCopyrightText: 2024 The Crossplane Authors <https://crossplane.io>
//
// SPDX-License-Identifier: Apache-2.0

package apis_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	clusterapis "github.com/upbound/provider-aws/v2/apis/cluster"
	namespacedapis "github.com/upbound/provider-aws/v2/apis/namespaced"
	"github.com/upbound/provider-aws/v2/internal/apis"
)

// GetManagedResource("s3control.aws.upbound.io", "v1beta1", "AccessPoint", "AccessPointList")
var refRe = regexp.MustCompile(`GetManagedResource\("([^"]+)", "([^"]+)", "([^"]+)", "([^"]+)"\)`)

// TestFamilyRefs checks that a family binary built with family build
// tags registers every kind its resolvers look up. Without it, a
// missing group fails only at runtime with "no kind ... is registered".
//
//	FAMILY=s3 go test -tags "$(go run ./hack/familytags s3)" ./internal/apis
func TestFamilyRefs(t *testing.T) {
	fam := os.Getenv("FAMILY")
	if fam == "" {
		t.Skip("FAMILY not set")
	}
	// Build the resolver scheme as cmd/provider/<family> does.
	if err := apis.BuildScheme(clusterapis.AddToSchemes); err != nil {
		t.Fatal(err)
	}
	if err := apis.BuildScheme(namespacedapis.AddToSchemes); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, scope := range []string{"cluster", "namespaced"} {
		dir := filepath.Join("..", "..", "apis", scope, fam)
		err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, m := range refRe.FindAllStringSubmatch(string(b), -1) {
				n++
				if _, _, err := apis.GetManagedResource(m[1], m[2], m[3], m[4]); err != nil {
					t.Errorf("%s: %v", p, err)
				}
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	t.Logf("family %s: %d resolver lookups checked", fam, n)
}
