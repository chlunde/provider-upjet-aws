// SPDX-FileCopyrightText: 2024 The Crossplane Authors <https://crossplane.io>
//
// SPDX-License-Identifier: Apache-2.0

// familytags prints the build tags a family provider needs when built
// from a tree prepared by hack/splitregister and scripts/tag.sh, so it
// links only its own controllers and the API groups it needs:
//
//	controller_s3                     Setup_s3 and its controllers
//	configprovider configregistry     config.GetProvider
//	s3                                the family's APIs and config
//	+ config dirs configuring its resources  e.g. ebs for ec2 (aws_ebs_volume)
//	+ groups its resolvers look up    s3control, kms, ... (by GVK string)
//	+ Go import closure of the above  (fixed point)
//
// A group tag enables apis/*/<g>, config/*/<g> and the group's
// registration files. Other groups' controllers are never linked.
// Resolvers only run for the family's own kinds, so resolver targets
// are taken from the family group alone.
//
// Usage: go run ./hack/familytags s3  ->  "configprovider ... s3 s3control ..."
package main

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const module = "github.com/upbound/provider-aws/v2/"

var (
	// GetManagedResource("s3control.aws.upbound.io", ...) -> s3control
	resolverRe = regexp.MustCompile(`GetManagedResource\("([a-z0-9]+)\.aws(?:\.m)?\.upbound\.io"`)
	// o.Provider.Resources["aws_s3_bucket"] -> aws_s3_bucket
	resourceRe = regexp.MustCompile(`Resources\["([a-z0-9_]+)"\]`)
	// .../apis/cluster/ec2/v1beta1                -> ec2
	// .../config/namespaced/common/apis/lambda    -> lambda
	importRe = regexp.MustCompile(`^` + regexp.QuoteMeta(module) +
		`(?:apis|internal/controller|config)/(?:cluster|namespaced)/(?:common/apis/)?([a-z0-9]+)(?:/|$)`)
	versionRe = regexp.MustCompile(`^v[0-9]+((alpha|beta)[0-9]+)?$`)
	scopes    = []string{"cluster", "namespaced"}
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: familytags <family>")
		os.Exit(2)
	}
	tags, err := closure(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "familytags:", err)
		os.Exit(1)
	}
	fmt.Println(strings.Join(tags, " "))
}

// closure returns the sorted tag set for family fam.
func closure(fam string) ([]string, error) {
	if fam == "monolith" {
		return []string{"all"}, nil
	}
	refs, err := resolverRefs(fam)
	if err != nil {
		return nil, err
	}
	cfgs, err := configDirs(fam)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	todo := append(append([]string{fam}, refs...), cfgs...)
	for len(todo) > 0 {
		g := todo[0]
		todo = todo[1:]
		if set[g] {
			continue
		}
		set[g] = true
		deps, err := imports(g, g == fam)
		if err != nil {
			return nil, err
		}
		todo = append(todo, deps...)
	}
	tags := []string{"controller_" + fam, "configprovider", "configregistry"}
	for g := range set {
		tags = append(tags, g)
	}
	sort.Strings(tags)
	return tags, nil
}

// groupDirs lists the directories a group tag enables and, if ctrl,
// the group's controllers.
func groupDirs(g string, ctrl bool) []string {
	var dirs []string
	for _, s := range scopes {
		dirs = append(dirs, filepath.Join("apis", s, g), filepath.Join("config", s, g))
		if ctrl {
			dirs = append(dirs, filepath.Join("internal/controller", s, g))
		}
	}
	return dirs
}

// goFiles calls fn for every .go file below dirs; missing dirs are skipped.
func goFiles(dirs []string, fn func(path string) error) error {
	for _, d := range dirs {
		err := filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return filepath.SkipDir
			}
			if err != nil || e.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			return fn(p)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// grep returns submatch 1 of re in all .go files below dirs.
func grep(re *regexp.Regexp, dirs []string) ([]string, error) {
	var out []string
	err := goFiles(dirs, func(p string) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range re.FindAllSubmatch(b, -1) {
			out = append(out, string(m[1]))
		}
		return nil
	})
	return out, err
}

// resolverRefs returns the groups whose kinds g's resolvers look up.
func resolverRefs(g string) ([]string, error) {
	return grep(resolverRe, groupDirs(g, false))
}

// configDirs returns the config/*/<dir> packages that configure one of the
// family's Terraform resources, e.g. ebs for ec2's aws_ebs_volume.
func configDirs(fam string) ([]string, error) {
	var ctrl []string
	for _, s := range scopes {
		ctrl = append(ctrl, filepath.Join("internal/controller", s, fam))
	}
	res, err := grep(resourceRe, ctrl)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range scopes {
		ents, err := os.ReadDir(filepath.Join("config", s))
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if !e.IsDir() || e.Name() == "common" {
				continue
			}
			ok, err := mentions(filepath.Join("config", s, e.Name()), res)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, e.Name())
			}
		}
	}
	return out, nil
}

// mentions reports whether dir adds a configurator for any of names.
func mentions(dir string, names []string) (bool, error) {
	found := false
	err := goFiles([]string{dir}, func(p string) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, n := range names {
			if bytes.Contains(b, []byte("AddResourceConfigurator("+strconv.Quote(n))) {
				found = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found, err
}

// imports returns the groups whose packages g's packages import.
func imports(g string, ctrl bool) ([]string, error) {
	var deps []string
	fset := token.NewFileSet()
	err := goFiles(groupDirs(g, ctrl), func(p string) error {
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, s := range f.Imports {
			path, _ := strconv.Unquote(s.Path.Value)
			m := importRe.FindStringSubmatch(path)
			if m == nil || versionRe.MatchString(m[1]) || m[1] == "common" {
				continue
			}
			deps = append(deps, m[1])
		}
		return nil
	})
	return deps, err
}
