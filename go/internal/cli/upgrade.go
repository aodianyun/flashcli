package cli

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aodianyun/flashcli/go/internal/installmeta"
	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/selfupdate"
	"github.com/aodianyun/flashcli/go/internal/venv"
	"github.com/aodianyun/flashcli/go/internal/version"
)

const (
	defaultReleaseBase = "https://github.com/aodianyun/flashcli/releases/download"
	defaultReleaseAPI  = "https://api.github.com/repos/aodianyun/flashcli/releases/latest"
	giteeReleaseBase   = "https://gitee.com/aodiansoft/flashcli/releases/download"
	giteeReleaseAPI    = "https://gitee.com/api/v5/repos/aodiansoft/flashcli/releases/latest"
	checksumsAsset     = "sha256sums.txt"
)

// releaseDefaults selects the Gitee release mirror when mirror mode is on.
// Explicit --base-url / FLASHCLI_GO_RELEASE_* values still take precedence.
func releaseDefaults() (base, api string) {
	if mirror.Enabled() {
		return giteeReleaseBase, giteeReleaseAPI
	}
	return defaultReleaseBase, defaultReleaseAPI
}

func upgradeCmd() *cobra.Command {
	var check bool
	var targetVersion string
	var baseURL string
	var downloadURL string
	var sha256Hex string
	var target string
	var insecure bool

	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Download and install a new flashcli binary",
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			ctx := cmd.Context()
			client := &http.Client{}
			defaultBase, defaultAPI := releaseDefaults()
			base := firstNonEmpty(baseURL, os.Getenv("FLASHCLI_GO_RELEASE_BASE"), defaultBase)
			api := firstNonEmpty(os.Getenv("FLASHCLI_GO_RELEASE_API"), defaultAPI)

			exe, err := selfupdate.Executable()
			if err != nil {
				return err
			}
			if target == "" {
				target = exe
			}
			sameTarget := sameInstallPath(exe, target)

			if check {
				latest := targetVersion
				if latest == "" {
					var err error
					latest, err = selfupdate.LatestVersion(ctx, client, api)
					if err != nil {
						return err
					}
				}
				fmt.Fprintf(out, "current: %s\nlatest:  %s\n", version.Version, latest)
				return nil
			}

			fromRelease := downloadURL == ""
			asset := ""
			want := strings.TrimSpace(sha256Hex)
			url := downloadURL
			ver := targetVersion
			var sums map[string]string
			markerPath := installmeta.Path(exe)
			marker, markerErr := installmeta.Load(markerPath)
			if markerErr != nil && !os.IsNotExist(markerErr) {
				return fmt.Errorf("invalid install marker %s: %w (reinstall with the installer before upgrading)", markerPath, markerErr)
			}
			standaloneMarker := markerErr == nil
			standaloneCurrent := standaloneMarker && sameTarget
			if url == "" {
				if ver == "" {
					var err error
					ver, err = selfupdate.LatestVersion(ctx, client, api)
					if err != nil {
						return err
					}
				}
				asset = selfupdate.AssetName(goruntime.GOOS, goruntime.GOARCH)
				url = selfupdate.ReleaseURL(base, ver, asset)
				if (want == "" && !insecure) || standaloneCurrent {
					sumsURL := selfupdate.ReleaseURL(base, ver, checksumsAsset)
					blob, err := selfupdate.Download(ctx, client, sumsURL)
					if err != nil {
						if standaloneCurrent {
							return fmt.Errorf("could not download checksum manifest needed to update the bundled wheel: %w", err)
						}
						return fmt.Errorf("%w (pass --sha256 or --insecure to override)", err)
					}
					sums = selfupdate.ParseChecksums(string(blob))
					if want == "" {
						want = sums[asset]
					}
					if want == "" && !insecure {
						return fmt.Errorf("%s not found in %s", asset, sumsURL)
					}
				}
			}

			data, err := selfupdate.Download(ctx, client, url)
			if err != nil {
				return err
			}
			if want != "" {
				if err := selfupdate.Verify(data, want); err != nil {
					return err
				}
			} else if !insecure {
				return errors.New("refusing to install without a checksum (pass --sha256 or --insecure)")
			}
			wheelName, wheelData := "", []byte(nil)
			if fromRelease && standaloneCurrent && sums != nil {
				wheelName = selectWheelAsset(sums)
				if wheelName != "" {
					wheelURL := selfupdate.ReleaseURL(base, ver, wheelName)
					wheelData, err = selfupdate.Download(ctx, client, wheelURL)
					if err != nil {
						return err
					}
					if err := selfupdate.Verify(wheelData, sums[wheelName]); err != nil {
						return fmt.Errorf("verify %s: %w", wheelName, err)
					}
				}
			}
			var previousBinary []byte
			if standaloneCurrent {
				previousBinary, _ = os.ReadFile(target)
			}
			if err := selfupdate.Replace(target, data); err != nil {
				return err
			}
			if fromRelease && standaloneCurrent {
				if wheelName != "" {
					wheelTarget := filepath.Join(filepath.Dir(target), wheelName)
					if err := selfupdate.Replace(wheelTarget, wheelData); err != nil {
						if previousBinary != nil {
							if rerr := selfupdate.Replace(target, previousBinary); rerr != nil {
								fmt.Fprintf(cmd.ErrOrStderr(), "warn: restore previous binary: %v\n", rerr)
							}
						}
						return fmt.Errorf("update bundled bundle wheel: %w", err)
					}
				}
				removeOldWheels(filepath.Dir(target), wheelName)
				if wheelName != "" {
					if err := venv.DropLocalBundleSpec(); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warn: update install.env bundle source: %v\n", err)
					}
				}
				if marker != nil {
					marker.Version = ver
					if err := installmeta.Save(markerPath, *marker); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warn: update install marker: %v\n", err)
					}
				}
			}
			if fromRelease {
				// Keep the bundle protocol pinned to the release we just installed
				// instead of a moving branch. Explicit --url installs are left alone.
				if err := venv.PinInstallRef(ver); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "warn: update install.env: %v\n", err)
				}
			}
			fmt.Fprintf(out, "[ok] upgraded %s -> %s\n", paths.Display(target), firstNonEmpty(ver, "latest"))
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "Only check the latest version")
	cmd.Flags().StringVar(&targetVersion, "version", "", "Target version (default: latest)")
	cmd.Flags().StringVar(&baseURL, "base-url", "", "Release base URL")
	cmd.Flags().StringVar(&downloadURL, "url", "", "Explicit binary URL")
	cmd.Flags().StringVar(&sha256Hex, "sha256", "", "Expected sha256 of the binary")
	cmd.Flags().StringVar(&target, "target", "", "Install path (default: running binary)")
	cmd.Flags().BoolVar(&insecure, "insecure", false, "Allow installing without a checksum")
	return cmd
}

func sameInstallPath(a, b string) bool {
	aa, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	bb, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	if resolved, rerr := filepath.EvalSymlinks(aa); rerr == nil {
		aa = resolved
	}
	if resolved, rerr := filepath.EvalSymlinks(bb); rerr == nil {
		bb = resolved
	}
	if goruntime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
	}
	return filepath.Clean(aa) == filepath.Clean(bb)
}

func selectWheelAsset(sums map[string]string) string {
	best := ""
	for name := range sums {
		if !strings.HasPrefix(name, "flashcli_bundle-") || !strings.HasSuffix(name, ".whl") {
			continue
		}
		if best == "" {
			best = name
			continue
		}
		if version.Compare(wheelVersion(name), wheelVersion(best)) > 0 {
			best = name
		}
	}
	return best
}

func wheelVersion(name string) string {
	rest := strings.TrimPrefix(filepath.Base(name), "flashcli_bundle-")
	if i := strings.IndexByte(rest, '-'); i > 0 {
		return rest[:i]
	}
	return rest
}

// removeOldWheels keeps at most keep in the standalone bin directory. When a
// target release has no wheel (legacy release), every old wheel is removed so
// the existing install.env git fallback is used instead of a stale wheel.
func removeOldWheels(dir, keep string) {
	matches, _ := filepath.Glob(filepath.Join(dir, "flashcli_bundle-*.whl"))
	for _, p := range matches {
		if keep != "" && filepath.Base(p) == keep {
			continue
		}
		_ = os.Remove(p)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
