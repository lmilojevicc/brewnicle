package history

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// catchUpMarginDays is how far before the base history each successive fetch
// reaches. Branches merged after the base usually forked within three weeks of
// it; the later steps cover long-lived ones before giving up on a catch-up.
// Each step only downloads what the previous ones did not.
var catchUpMarginDays = [...]int{21, 45, 90, 180, 365}

// maxShallowBoundary bounds the command line built by catchUpComplete.
const maxShallowBoundary = 4000

// errCatchUpIncomplete means a bounded fetch cannot prove it holds every commit
// made since the base history, so only a complete clone is exact.
var errCatchUpIncomplete = errors.New("recent history does not connect to the known history")

// catchUp extends base to the current remote tip using only recent commits. It
// works in a shallow repository, which holds no data that cannot be fetched
// again: a damaged or outdated one is replaced instead of repaired.
func (c *Cache) catchUp(ctx context.Context, repo string, exists bool, remote string, head remoteHead, base RepoState, progress ProgressFunc) (RepoUpdate, error) {
	if exists {
		if err := c.validateRepositoryConfig(ctx, repo, remote); err != nil {
			return RepoUpdate{}, nonRecoverableError{fmt.Errorf("unsafe history repository config: %w", err)}
		}
		update, err := c.catchUpExisting(ctx, repo, remote, head, base, progress)
		if err == nil || !catchUpCanFallBack(ctx, err) {
			return update, err
		}
		if err = c.removeAll()(repo); err != nil {
			return RepoUpdate{}, nonRecoverableError{err}
		}
	}

	tmp, err := c.initCatchUpRepository(ctx, repo, remote)
	if err != nil {
		return RepoUpdate{}, err
	}
	defer func() { _ = c.removeAll()(tmp) }()
	update, err := c.fetchAndExtend(ctx, tmp, remote, head.branch, base, progress)
	if err != nil {
		return RepoUpdate{}, err
	}
	if err = c.rename()(tmp, repo); err != nil {
		return RepoUpdate{}, err
	}
	// An interrupted full clone from an earlier run is now redundant. Leaving it
	// behind only wastes disk, so failing to remove it is not an error.
	_ = c.removeBootstrapRepository(bootstrapRepoName(base.Repo))
	return update, nil
}

// initCatchUpRepository creates an empty repository beside repo, under a name
// that cleanupAbandonedCandidates removes if this process is interrupted.
func (c *Cache) initCatchUpRepository(ctx context.Context, repo, remote string) (string, error) {
	tmp, err := os.MkdirTemp(filepath.Dir(repo), "."+filepath.Base(repo)+"-tmp-")
	if err != nil {
		return "", err
	}
	commands := [][]string{{"init", "--quiet", "--bare", tmp}}
	for _, setting := range [][2]string{{"remote.origin.url", remote}, {"remote.origin.promisor", "true"}, {"remote.origin.partialclonefilter", "blob:none"}} {
		commands = append(commands, []string{"--git-dir", tmp, "config", setting[0], setting[1]})
	}
	for _, args := range commands {
		if _, err = c.git().Run(ctx, "", args...); err != nil {
			return "", errors.Join(err, c.removeAll()(tmp))
		}
	}
	return tmp, nil
}

// Compact replaces complete clones, which versions before 0.3.1 always made,
// with the small shallow repositories later refreshes need. It returns the disk
// space freed. published must already be saved in the index: Compact changes
// neither events nor cursors, and keeps a clone it cannot safely replace.
func (c *Cache) Compact(ctx context.Context, published State, progress ProgressFunc) (int64, error) {
	var freed int64
	var errs []error
	for _, state := range []RepoState{published.Core, published.Cask} {
		size, err := c.compactRepository(ctx, state, progress)
		freed += size
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", state.Repo, err))
		}
	}
	return freed, errors.Join(errs...)
}

func (c *Cache) compactRepository(ctx context.Context, state RepoState, progress ProgressFunc) (int64, error) {
	repo, exists, err := c.safeRepository(repoName(state.Repo))
	if err != nil || !exists {
		return 0, err
	}
	if shallow, shallowErr := isShallowRepository(repo); shallowErr != nil || shallow {
		return 0, shallowErr
	}
	if progress != nil {
		progress(string(state.Repo) + ": shrinking old history cache")
	}
	tmp, err := c.initCatchUpRepository(ctx, repo, state.RemoteURL)
	if err != nil {
		return 0, err
	}
	defer func() { _ = c.removeAll()(tmp) }()
	// This proves the replacement can extend the published history exactly.
	if _, err = c.fetchSinceBase(ctx, tmp, state.RemoteURL, state.BranchRef, state, nil); err != nil {
		return 0, err
	}
	before, err := diskUsage(repo)
	if err != nil {
		return 0, err
	}
	after, err := diskUsage(tmp)
	if err != nil || after >= before {
		return 0, err
	}
	if err = c.replaceRepository(repo, tmp); err != nil {
		return 0, err
	}
	return before - after, nil
}

func diskUsage(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	return total, err
}

func (c *Cache) catchUpExisting(ctx context.Context, repo, remote string, head remoteHead, base RepoState, progress ProgressFunc) (RepoUpdate, error) {
	observed, err := c.observeRef(ctx, repo, PublishedRef)
	if err != nil {
		return RepoUpdate{}, err
	}
	present, err := c.objectIsCommit(ctx, repo, base.TipOID)
	if err != nil {
		return RepoUpdate{}, err
	}
	if !present {
		return RepoUpdate{}, errCatchUpIncomplete
	}
	var update RepoUpdate
	if head.oid == base.TipOID {
		update = unchangedUpdate(base, head.branch)
	} else if update, err = c.fetchAndExtend(ctx, repo, remote, head.branch, base, progress); err != nil {
		return RepoUpdate{}, err
	}
	update.PublishedExpectation.ExpectedOID = observed
	return update, nil
}

func (c *Cache) fetchAndExtend(ctx context.Context, repo, remote, branch string, base RepoState, progress ProgressFunc) (RepoUpdate, error) {
	newOID, err := c.fetchSinceBase(ctx, repo, remote, branch, base, progress)
	if err != nil {
		return RepoUpdate{}, err
	}
	if newOID == base.TipOID {
		return unchangedUpdate(base, branch), nil
	}
	if progress != nil {
		progress(string(base.Repo) + ": scanning new commits only")
	}
	delta, err := c.scanner().Scan(ctx, repo, Revision{FromOID: base.TipOID, ToOID: newOID}, base.Repo)
	if err != nil {
		return RepoUpdate{}, err
	}
	state := base
	state.BranchRef, state.TipOID, state.Events = branch, newOID, MergeEventsMin(base.Events, delta)
	if err = validateCandidateState(state, remote); err != nil {
		return RepoUpdate{}, err
	}
	return RepoUpdate{State: state, Mode: ScanIncremental, BaseOID: base.TipOID}, nil
}

func (c *Cache) fetchSinceBase(ctx context.Context, repo, remote, branch string, base RepoState, progress ProgressFunc) (string, error) {
	// The newest add never postdates the base tip in practice, and an early or
	// skewed estimate only changes how much is fetched: catchUpComplete decides
	// whether the result is usable.
	var newest time.Time
	for _, at := range base.Events {
		if at.After(newest) {
			newest = at
		}
	}
	for step, days := range catchUpMarginDays {
		if progress != nil {
			detail := ": fetching recent commits"
			if step > 0 {
				detail = fmt.Sprintf(": reaching back %d days for older branches", days)
			}
			progress(string(base.Repo) + detail)
		}
		since := max(newest.AddDate(0, 0, -days).Unix(), 1)
		if err := c.fetch(ctx, repo, remote, branch, "--shallow-since="+strconv.FormatInt(since, 10)); err != nil {
			return "", err
		}
		newOID, err := c.resolveCommit(ctx, repo, FetchedRef)
		if err != nil {
			return "", err
		}
		present, err := c.objectIsCommit(ctx, repo, base.TipOID)
		if err != nil {
			return "", err
		}
		if !present {
			break // rewritten upstream; reaching further back cannot help
		}
		complete, err := c.catchUpComplete(ctx, repo, base.TipOID, newOID)
		if err != nil {
			return "", err
		}
		if complete {
			return newOID, nil
		}
	}
	return "", errCatchUpIncomplete
}

// catchUpComplete reports whether base..tip is exact despite the shallow
// boundary. Git hides the parents of every boundary commit. That is harmless
// when the boundary commit is an ancestor of base, because everything beneath
// it is too. A boundary commit inside base..tip could hide new commits, and it
// is detected by excluding all boundary commits and comparing range sizes.
func (c *Cache) catchUpComplete(ctx context.Context, repo, base, tip string) (bool, error) {
	ancestor, err := c.isAncestor(ctx, repo, base, tip)
	if err != nil || !ancestor {
		return false, err
	}
	if err = rejectSymlink(repo, "shallow", false); err != nil {
		return false, err
	}
	raw, err := os.ReadFile(filepath.Join(repo, "shallow"))
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	boundary := strings.Fields(string(raw))
	if len(boundary) > maxShallowBoundary {
		return false, nil
	}
	// The boundary can name commits the server did not send.
	args := []string{"--git-dir", repo, "rev-list", "--count", "--ignore-missing", tip, "^" + base}
	all, err := c.git().Run(ctx, "", args...)
	if err != nil {
		return false, err
	}
	for _, oid := range boundary {
		if !ValidOID(oid) {
			return false, fmt.Errorf("invalid shallow boundary %q", oid)
		}
		args = append(args, "^"+oid)
	}
	connected, err := c.git().Run(ctx, "", args...)
	if err != nil {
		return false, err
	}
	return string(all) == string(connected), nil
}

func unchangedUpdate(base RepoState, branch string) RepoUpdate {
	state := base
	state.BranchRef, state.Events = branch, CloneEvents(base.Events)
	return RepoUpdate{State: state, Mode: ScanUnchanged, BaseOID: base.TipOID}
}

// catchUpCanFallBack separates failures a complete clone can fix from ones it
// would only repeat more slowly, such as being offline or out of disk.
func catchUpCanFallBack(ctx context.Context, err error) bool {
	if errors.Is(err, errCatchUpIncomplete) {
		return true
	}
	var nonRecoverable nonRecoverableError
	if ctx.Err() != nil || errors.As(err, &nonRecoverable) || isNetworkOrAuthError(err) || isLocalResourceError(err) {
		return false
	}
	status, ok := commandStatus(err)
	return ok && status > 0
}

func isShallowRepository(repo string) (bool, error) {
	_, err := os.Lstat(filepath.Join(repo, "shallow"))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}
