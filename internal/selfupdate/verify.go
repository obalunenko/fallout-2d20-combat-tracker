package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/obalunenko/fallout/internal/app"
)

// Verify checks one GitHub release object, read from release, against the
// release contract compiled into this binary, as every supported platform
// would see it (release contract v1 §7): the release is not a draft (§4.1),
// its tag is a version (§2), its required assets are complete (§3), each
// platform maps to exactly one asset, and the file of that asset in assetsDir
// has the asset's digest. It skips the channel and "newer" rules, which depend
// on the installed copy, so a prerelease is checked like a stable release.
//
// Verify writes one "ok" line per asset and the platforms it serves when the
// release passes, and otherwise one "FAIL" line per violation. It reports
// whether the release passes. The error is non-nil only when release is not
// one JSON object or out cannot be written.
func Verify(release io.Reader, assetsDir string, out io.Writer) (bool, error) {
	data, err := io.ReadAll(release)
	if err != nil {
		return false, fmt.Errorf("read release: %w", err)
	}
	var gr githubRelease
	if err := json.Unmarshal(data, &gr); err != nil {
		return false, fmt.Errorf("parse release: %w", err)
	}
	r := gr.release()

	var violations []error
	if r.Draft {
		violations = append(violations, errors.New("release is a draft"))
	}
	if _, ok := app.NormalizeVersion(r.Tag); !ok {
		violations = append(violations, fmt.Errorf("tag %q is not a SemVer 2.0 version without build metadata", r.Tag))
	}
	if err := app.ValidateInventory(r); err != nil {
		violations = append(violations, err)
	}

	var lines []string
	for _, group := range targetsByAsset() {
		line, err := verifyAsset(r, assetsDir, group)
		if err != nil {
			violations = append(violations, err)
			continue
		}
		lines = append(lines, line)
	}

	if len(violations) > 0 {
		// A joined error holds one violation per line.
		lines = strings.Split(errors.Join(violations...).Error(), "\n")
		for i := range lines {
			lines[i] = "FAIL " + lines[i]
		}
	}
	if _, err := io.WriteString(out, strings.Join(lines, "\n")+"\n"); err != nil {
		return false, fmt.Errorf("write report: %w", err)
	}
	return len(violations) == 0, nil
}

// assetTargets is one required asset of release contract v1 and the
// platforms it serves.
type assetTargets struct {
	asset   string
	targets []app.ReleaseTarget
}

// targetsByAsset groups app.ReleaseTargets by asset, in contract order.
func targetsByAsset() []assetTargets {
	var groups []assetTargets
	index := make(map[string]int)
	for _, t := range app.ReleaseTargets() {
		i, ok := index[t.Asset]
		if !ok {
			i = len(groups)
			index[t.Asset] = i
			groups = append(groups, assetTargets{asset: t.Asset})
		}
		groups[i].targets = append(groups[i].targets, t)
	}
	return groups
}

// verifyAsset checks that every platform of group selects the single asset of
// r named group.asset, and that its file in dir has the asset's digest. It
// returns the "ok" line of the asset, or every violation joined.
func verifyAsset(r app.Release, dir string, group assetTargets) (string, error) {
	var (
		errs      []error
		asset     app.ReleaseAsset
		platforms []string
	)
	for _, t := range group.targets {
		platform := t.OS + "/" + t.Arch
		platforms = append(platforms, platform)
		a, ok := app.AssetFor(r, t.OS, t.Arch)
		if !ok {
			errs = append(errs, fmt.Errorf("target %s: no single asset %s", platform, group.asset))
			continue
		}
		asset = a
	}
	if len(errs) > 0 {
		return "", errors.Join(errs...)
	}

	digest, err := fileDigest(filepath.Join(dir, asset.Name))
	if err != nil {
		return "", fmt.Errorf("asset %s: %w", asset.Name, err)
	}
	if digest != asset.Digest {
		return "", fmt.Errorf("asset %s: digest mismatch: file has %s, release lists %q", asset.Name, digest, asset.Digest)
	}
	return fmt.Sprintf("ok %s %s %s", strings.Join(platforms, ","), asset.Name, digest), nil
}

// fileDigest returns the SHA-256 of the file at path as "sha256:<hex>".
func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	// A read error of an *os.File already names the path.
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}
