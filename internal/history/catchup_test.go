package history

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// catchUpFixture is an upstream whose main branch gains one formula per call to
// add. Dates are explicit because catch-up fetches are bounded by commit time.
type catchUpFixture struct {
	gitFixture
	cache Cache
	scans *recordingScanner
}

func newCatchUpFixture(t *testing.T) catchUpFixture {
	f := newGitFixture(t)
	if err := os.MkdirAll(filepath.Join(f.dir, "Formula"), 0755); err != nil {
		t.Fatal(err)
	}
	f.run(nil, "config", "uploadpack.allowFilter", "true")
	scans := &recordingScanner{inner: Scanner{Git: f.bin}}
	remote := "file://" + f.dir
	return catchUpFixture{f, Cache{Root: filepath.Join(t.TempDir(), "cache"), Git: ExecGit{Binary: f.bin}, Scanner: scans, remotes: map[RepoKind]string{RepoCore: remote}}, scans}
}

func (f catchUpFixture) add(day, name string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "Formula", name+".rb"), []byte(name), 0644); err != nil {
		f.t.Fatal(err)
	}
	f.run(nil, "add", ".")
	f.commit(day+"T00:00:00Z", name)
}

func (f catchUpFixture) merge(day, branch string) {
	f.t.Helper()
	date := day + "T00:00:00Z"
	f.run([]string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, "merge", "-q", "--no-ff", "-m", "merge "+branch, branch)
}

// scan returns the authoritative full-history state for the current tip.
func (f catchUpFixture) scan() RepoState {
	f.t.Helper()
	tip := f.oid("main")
	events, err := (Scanner{Git: f.bin}).Scan(context.Background(), filepath.Join(f.dir, ".git"), Revision{ToOID: tip}, RepoCore)
	if err != nil {
		f.t.Fatal(err)
	}
	return RepoState{Repo: RepoCore, RemoteURL: f.cache.remotes[RepoCore], BranchRef: "refs/heads/main", TipOID: tip, AlgorithmVersion: AlgorithmVersion, Complete: true, Events: events}
}

func (f catchUpFixture) prepare(base RepoState) (RepoUpdate, string) {
	f.t.Helper()
	var progress []string
	update, err := f.cache.prepareRepo(context.Background(), RepoCore, base, func(detail string) { progress = append(progress, detail) }, false)
	if err != nil {
		f.t.Fatalf("%v; progress %v", err, progress)
	}
	if want := f.scan(); !reflect.DeepEqual(update.State, want) {
		f.t.Fatalf("state differs from a full scan\ngot  %+v\nwant %+v\nprogress %v", update.State, want, progress)
	}
	return update, strings.Join(progress, "\n")
}

func (f catchUpFixture) shallow() bool {
	f.t.Helper()
	shallow, err := isShallowRepository(filepath.Join(f.cache.Root, "core.git"))
	if err != nil {
		f.t.Fatal(err)
	}
	return shallow
}

func TestCatchUpFetchesOnlyRecentHistoryAndReusesIt(t *testing.T) {
	f := newCatchUpFixture(t)
	f.add("2024-01-01", "ancient")
	f.add("2026-01-01", "seeded")
	base := f.scan()
	f.add("2026-01-05", "fresh")

	update, _ := f.prepare(base)
	if update.Mode != ScanIncremental || update.BaseOID != base.TipOID || !f.shallow() {
		t.Fatalf("mode %s base %s shallow %v", update.Mode, update.BaseOID, f.shallow())
	}
	if err := f.cache.ReconcilePublished(context.Background(), Prepared{Updates: [2]RepoUpdate{update, update}}); err == nil {
		t.Fatal("second reconcile of the same expectation should report the moved ref")
	}

	// The next refresh extends the same shallow repository.
	f.add("2026-02-20", "later")
	next, _ := f.prepare(update.State)
	if next.Mode != ScanIncremental || next.PublishedExpectation.ExpectedOID != update.State.TipOID || !f.shallow() {
		t.Fatalf("mode %s expectation %+v shallow %v", next.Mode, next.PublishedExpectation, f.shallow())
	}
	scans := len(f.scans.revisions)
	unchanged, progress := f.prepare(next.State)
	if unchanged.Mode != ScanUnchanged || len(f.scans.revisions) != scans || strings.Contains(progress, "fetching") {
		t.Fatalf("mode %s scans %v progress %s", unchanged.Mode, f.scans.revisions, progress)
	}
}

func TestCatchUpReachesFurtherBackForOldBranches(t *testing.T) {
	f := newCatchUpFixture(t)
	f.add("2025-01-01", "ancient")
	f.add("2025-10-20", "fork-point")
	f.run(nil, "checkout", "-q", "-b", "slow")
	// Committed long before the base but merged after it: a 21-day margin hides
	// this commit entirely.
	f.add("2025-10-25", "slow-review")
	f.add("2026-01-04", "slow-followup")
	f.run(nil, "checkout", "-q", "main")
	f.add("2025-12-20", "recent")
	f.add("2026-01-01", "seeded")
	base := f.scan()
	f.merge("2026-01-05", "slow")

	update, progress := f.prepare(base)
	if update.Mode != ScanIncremental || !strings.Contains(progress, "reaching back 90 days") || !f.shallow() {
		t.Fatalf("mode %s shallow %v progress %s", update.Mode, f.shallow(), progress)
	}
}

func TestCatchUpFallsBackToCompleteHistory(t *testing.T) {
	t.Run("branch older than every margin", func(t *testing.T) {
		f := newCatchUpFixture(t)
		f.add("2020-01-01", "ancient")
		f.run(nil, "checkout", "-q", "-b", "slow")
		f.add("2020-02-01", "forgotten")
		f.run(nil, "checkout", "-q", "main")
		f.add("2025-12-20", "recent")
		f.add("2026-01-01", "seeded")
		base := f.scan()
		f.merge("2026-01-05", "slow")
		if update, _ := f.prepare(base); update.Mode != ScanFull || f.shallow() {
			t.Fatalf("mode %s shallow %v", update.Mode, f.shallow())
		}
	})
	t.Run("rewritten upstream", func(t *testing.T) {
		f := newCatchUpFixture(t)
		f.add("2025-12-20", "kept")
		f.add("2026-01-01", "dropped")
		base := f.scan()
		f.run(nil, "reset", "-q", "--hard", "HEAD~1")
		f.add("2026-01-02", "replacement")
		update, _ := f.prepare(base)
		if _, ok := update.State.Events["dropped"]; ok || update.Mode != ScanFull {
			t.Fatalf("mode %s events %v", update.Mode, update.State.Events)
		}
	})
}

func TestCatchUpReplacesUnusableShallowRepository(t *testing.T) {
	f := newCatchUpFixture(t)
	f.add("2024-01-01", "ancient")
	f.add("2026-01-01", "seeded")
	first, _ := f.prepare(f.scan())
	f.add("2026-06-01", "much-later")
	newerSeed := f.scan() // for example, the application was upgraded
	f.add("2026-06-02", "newest")
	if err := os.WriteFile(filepath.Join(f.cache.Root, "core.git", "shallow.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, base := range []RepoState{first.State, newerSeed} {
		if update, _ := f.prepare(base); update.Mode != ScanIncremental || !f.shallow() {
			t.Fatalf("mode %s shallow %v", update.Mode, f.shallow())
		}
	}
}

func TestCatchUpOfflineDoesNotAttemptCompleteClone(t *testing.T) {
	f := newCatchUpFixture(t)
	f.add("2026-01-01", "seeded")
	base := f.scan()
	f.add("2026-01-02", "fresh")
	inner := f.cache.Git
	f.cache.Git = gitRunnerFunc(func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		switch gitOperation(args) {
		case "fetch":
			return nil, newCommandError(args, []byte("fatal: Could not resolve host: github.com"), exec.Command("false").Run())
		case "clone":
			t.Fatal("offline catch-up started a complete clone")
		}
		return inner.Run(ctx, dir, args...)
	})
	if _, err := f.cache.prepareRepo(context.Background(), RepoCore, base, nil, false); err == nil || !isNetworkOrAuthError(err) {
		t.Fatalf("error = %v", err)
	}
}

func TestBundledHistoryAvoidsRescanningExistingClone(t *testing.T) {
	f := newCatchUpFixture(t)
	f.add("2024-01-01", "ancient")
	if first, _ := f.prepare(RepoState{}); first.Mode != ScanFull {
		t.Fatal(first.Mode)
	}
	f.add("2026-01-01", "seeded")
	base := f.scan() // newer than the clone, whose published index was lost
	f.add("2026-01-02", "fresh")
	if update, _ := f.prepare(base); update.Mode != ScanIncremental || update.BaseOID != base.TipOID {
		t.Fatalf("mode %s base %s", update.Mode, update.BaseOID)
	}
}

func TestParseRemoteHead(t *testing.T) {
	oid := strings.Repeat("a", 40)
	head, err := parseRemoteHead("ref: refs/heads/main\tHEAD\n" + oid + "\tHEAD\n")
	if err != nil || head != (remoteHead{"refs/heads/main", oid}) {
		t.Fatal(head, err)
	}
	if head, err = parseRemoteHead("ref: refs/heads/main\tHEAD\nnot-an-oid\tHEAD\n"); err != nil || head.oid != "" {
		t.Fatal(head, err)
	}
	if _, err = parseRemoteHead(oid + "\tHEAD\n"); err == nil {
		t.Fatal("accepted a head without a branch")
	}
}

// fullCloneFixture returns an upstream whose cache is a complete clone, padded
// so that replacing it always frees space, and its published state.
func fullCloneFixture(t *testing.T) (catchUpFixture, State, string) {
	f := newCatchUpFixture(t)
	f.add("2024-01-01", "ancient")
	f.add("2026-01-01", "current")
	update, _ := f.prepare(RepoState{})
	repo := filepath.Join(f.cache.Root, "core.git")
	if update.Mode != ScanFull || f.shallow() {
		t.Fatalf("fixture is not a complete clone: %s", update.Mode)
	}
	if err := os.WriteFile(filepath.Join(repo, "padding"), make([]byte, 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	return f, State{Core: update.State, Cask: RepoState{Repo: RepoCask}}, repo
}

func cacheEntries(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestCompactReplacesCompleteCloneAndKeepsRefreshing(t *testing.T) {
	f, published, _ := fullCloneFixture(t)
	f.add("2026-01-03", "added-before-compaction") // upstream moves on meanwhile
	freed, err := f.cache.Compact(context.Background(), published, nil)
	if err != nil || freed < 900<<10 || !f.shallow() {
		t.Fatalf("freed %d shallow %v err %v", freed, f.shallow(), err)
	}
	if got := cacheEntries(t, f.cache.Root); !reflect.DeepEqual(got, []string{"core.git"}) {
		t.Fatalf("leftovers: %v", got)
	}
	f.add("2026-01-05", "added-after-compaction")
	update, progress := f.prepare(published.Core)
	if update.Mode != ScanIncremental || !f.shallow() {
		t.Fatalf("mode %s progress %s", update.Mode, progress)
	}
	if freed, err = f.cache.Compact(context.Background(), State{Core: update.State, Cask: published.Cask}, func(detail string) { t.Errorf("compacted twice: %s", detail) }); freed != 0 || err != nil {
		t.Fatal(freed, err)
	}
}

func TestCompactKeepsCloneWhenReplacementFails(t *testing.T) {
	for name, breakCache := range map[string]func(*catchUpFixture, *State){
		"offline": func(f *catchUpFixture, _ *State) {
			inner := f.cache.Git
			f.cache.Git = gitRunnerFunc(func(ctx context.Context, dir string, args ...string) ([]byte, error) {
				if gitOperation(args) == "fetch" {
					return nil, newCommandError(args, []byte("fatal: Could not resolve host: github.com"), exec.Command("false").Run())
				}
				return inner.Run(ctx, dir, args...)
			})
		},
		"rewritten upstream": func(_ *catchUpFixture, published *State) { published.Core.TipOID = strings.Repeat("a", 40) },
		"swap": func(f *catchUpFixture, _ *State) {
			f.cache.ops = &cacheOps{rename: func(from, to string) error {
				if strings.Contains(from, "-tmp-") {
					return os.ErrPermission
				}
				return os.Rename(from, to)
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, published, repo := fullCloneFixture(t)
			breakCache(&f, &published)
			if freed, err := f.cache.Compact(context.Background(), published, nil); err == nil || freed != 0 {
				t.Fatalf("freed %d err %v", freed, err)
			}
			if _, err := os.Stat(filepath.Join(repo, "padding")); err != nil || f.shallow() {
				t.Fatalf("complete clone was not preserved: %v", err)
			}
			if got := cacheEntries(t, f.cache.Root); !reflect.DeepEqual(got, []string{"core.git"}) {
				t.Fatalf("leftovers: %v", got)
			}
		})
	}
}
