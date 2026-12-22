#!/bin/sh
set -eu

NAME=crosstalk

version() {
	sed -n 's/^[[:space:]]*Version = "\(.*\)"$/\1/p' internal/mcpserver/server.go
}

stamp() {
	if [ -n "${TAG:-}" ]; then echo "-X github.com/GoodOlClint/crosstalk/internal/mcpserver.Version=${TAG#v}"; fi
}

asset() {
	echo "$NAME-$1-macos-universal"
}

check_tag() {
	tag="$1"
	ver="$(version)"
	[ -n "$ver" ] || {
		echo "cannot read mcpserver.Version" >&2
		exit 1
	}
	case "$tag" in
	"v$ver") ;;
	"v$ver"-rc.*[!0-9]* | "v$ver"-rc. | "v$ver"-rc.0[0-9]*)
		echo "tag $tag is not v$ver or v$ver-rc.N" >&2
		exit 1
		;;
	"v$ver"-rc.*) ;;
	*)
		echo "tag $tag is not v$ver or v$ver-rc.N" >&2
		exit 1
		;;
	esac
}

sha_of() {
	h="$(awk 'NR == 1 { print $1 }' "$1")" || exit 1
	case "$h" in
	*[!0-9a-f]* | "") h="" ;;
	esac
	[ "${#h}" = 64 ] || {
		echo "no sha256 in $1" >&2
		exit 1
	}
	echo "$h"
}

merge_and_wait() {
	repo="$1"
	pr="$2"
	timeout="$3"
	poll="$4"
	guard="$5"
	noauto="${6-}"
	precheck="${7-}"
	direct=
	refused=
	if [ -n "$noauto" ]; then
		direct=1
	else
		gh pr merge --auto --squash ${guard:+--match-head-commit "$guard"} --repo "$repo" "$pr" || {
			direct=1
			refused=1
			echo "auto-merge refused: enable \"Allow auto-merge\" in $repo Settings > General > Pull Requests; merging directly once required checks pass" >&2
		}
	fi
	waited=0
	while :; do
		status="$(gh pr view "$pr" --repo "$repo" --json state,mergeStateStatus --jq '.state + " " + .mergeStateStatus')"
		state="${status%% *}"
		case "$state" in
		MERGED)
			echo "merged: $pr"
			exit 0
			;;
		CLOSED)
			echo "closed without merging: $pr" >&2
			exit 1
			;;
		esac
		if [ -n "$direct" ]; then
			if [ "${status#* }" = CLEAN ]; then
				[ -z "$precheck" ] || "$precheck" || exit 1
				gh pr merge --squash ${guard:+--match-head-commit "$guard"} --repo "$repo" "$pr" || {
					echo "direct merge failed: $pr" >&2
					exit 1
				}
				echo "merged: $pr"
				exit 0
			fi
			failed="$(gh pr checks --required --repo "$repo" "$pr" --json bucket --jq '[.[] | select(.bucket == "fail")] | length' 2>/dev/null || true)"
			if [ "${failed:-0}" -gt 0 ] 2>/dev/null; then
				echo "required checks failed: $pr ${refused:+(auto-merge was refused; enable \"Allow auto-merge\" in $repo)}" >&2
				exit 1
			fi
		fi
		if [ "$waited" -ge "$timeout" ]; then
			echo "not merged after ${timeout}s: $pr (state $state, mergeStateStatus ${status#* })${refused:+; auto-merge was refused, enable \"Allow auto-merge\" in $repo}" >&2
			exit 1
		fi
		sleep "$poll"
		waited=$((waited + poll))
	done
}

case "${1:-}" in
check-tag)
	check_tag "${2:?usage: release-build.sh check-tag TAG}"
	;;
ci-scope)
	base="${2-}"
	head="${3:?usage: release-build.sh ci-scope BASE HEAD}"
	case "$base" in
	"" | 0000000000000000000000000000000000000000)
		echo code
		exit 0
		;;
	esac
	files="$(git diff --no-renames --name-only "$base" "$head")" || {
		echo code
		exit 0
	}
	[ -n "$files" ] || {
		echo code
		exit 0
	}
	if [ "$files" = .github/harness-compat.json ]; then
		case "$(git ls-tree "$head" -- "$files")" in
		"100644 blob "*) ;;
		*) echo "expected a regular compatibility record" >&2; exit 1 ;;
		esac
		original="$(git show "$base:$files")"
		git show "$head:$files" | jq -es --argjson base "$original" '
			def valid_date: . + "T00:00:00Z" | . == (fromdateiso8601 | todateiso8601);
			length == 1 and (.[0] |
				type == "object" and length > 0 and
				(($base | keys) - keys == []) and
				(keys - ["claude-code", "codex", "opencode", "pi"] == []) and
				all(.[]; keys == ["checked","tested"] and
					(.tested | test("^[0-9]+\\.[0-9]+\\.[0-9]+$")) and (.checked | valid_date)))' >/dev/null || {
			echo "invalid compatibility record" >&2
			exit 1
		}
		if [ "${GITHUB_EVENT_NAME:-}" = pull_request ]; then
			echo record
			exit 0
		fi
	fi
	scope=docs
	while IFS= read -r f; do
		case "$f" in
		*.md | docs/* | .claude-plugin/marketplace.json | .agents/plugins/marketplace.json) ;;
		*) scope=code ;;
		esac
	done <<EOT
$files
EOT
	echo "$scope"
	;;
is-final)
	tag="${2:?usage: release-build.sh is-final TAG}"
	check_tag "$tag"
	if [ "$tag" = "v$(version)" ]; then echo true; else echo false; fi
	;;
formula)
	usage="usage: release-build.sh formula TAG DIST DIST_LINUX"
	tag="${2:?$usage}"
	dist="${3:?$usage}"
	distlinux="${4:?$usage}"
	case "$tag" in
	v*[!0-9.]* | v*..* | v*. | v.* | v) bad=1 ;;
	v*.*.*) bad= ;;
	*) bad=1 ;;
	esac
	[ -z "$bad" ] || {
		echo "formula needs a final tag vX.Y.Z, got $tag" >&2
		exit 1
	}
	mac="$NAME-$tag-macos-universal.zip"
	amd="$NAME-$tag-linux-amd64.tar.gz"
	arm="$NAME-$tag-linux-arm64.tar.gz"
	mac_sha="$(sha_of "$dist/$mac.sha256")"
	amd_sha="$(sha_of "$distlinux/$amd.sha256")"
	arm_sha="$(sha_of "$distlinux/$arm.sha256")"
	base="https://github.com/GoodOlClint/CrossTalk/releases/download/$tag"
	sed -e "s|@BASE@|$base|g" \
		-e "s|@MAC@|$mac|" -e "s|@MAC_SHA@|$mac_sha|" \
		-e "s|@AMD@|$amd|" -e "s|@AMD_SHA@|$amd_sha|" \
		-e "s|@ARM@|$arm|" -e "s|@ARM_SHA@|$arm_sha|" <<'EOF'
class Crosstalk < Formula
  desc "Message other running agent sessions (Claude Code, Codex) by name"
  homepage "https://getcrosstalk.dev"
  license "MIT"

  on_macos do
    on_arm do
      url "@BASE@/@MAC@"
      sha256 "@MAC_SHA@"
    end
    on_intel do
      url "@BASE@/@MAC@"
      sha256 "@MAC_SHA@"
    end
  end

  on_linux do
    on_intel do
      url "@BASE@/@AMD@"
      sha256 "@AMD_SHA@"
    end
    on_arm do
      url "@BASE@/@ARM@"
      sha256 "@ARM_SHA@"
    end
  end

  def install
    bin.install "crosstalk"
  end

  def caveats
    <<~EOS
      Register CrossTalk with Claude Code and Codex:
        crosstalk install
      After `brew upgrade crosstalk`, running sessions refresh on their own once they are idle,
      and the plugin update runs on its own once the first session on the new version binds (unless `crosstalk install` already did it); a Codex thread binds at its first CrossTalk tool call.
      `crosstalk install` stays the manual path, and the only way to change registration, allow rules, PATH or Codex config.
      A session started before this feature, or with CROSSTALK_NO_AUTO_REFRESH=1, needs a restart by hand;
      with CROSSTALK_NO_AUTO_REFRESH=1 also run `crosstalk install`, which updates the plugin and gateway.
      `crosstalk install --check` (K11) lists shims that have not refreshed.
      Before `brew uninstall crosstalk`, run:
        crosstalk uninstall
      Restart running Claude and Codex sessions after uninstall.
    EOS
  end

  test do
    assert_equal version.to_s, shell_output("#{bin}/crosstalk version").strip
  end
end
EOF
	;;
land-pr)
	usage="usage: release-build.sh land-pr REPO BRANCH TITLE"
	repo="${2:?$usage}"
	branch="${3:?$usage}"
	title="${4:?$usage}"
	timeout="${LAND_PR_TIMEOUT:-2400}"
	poll="${LAND_PR_POLL:-30}"
	find_pr() {
		gh pr list --repo "$repo" --head "$branch" --state "$1" --json url --jq '.[0].url // empty'
	}
	merged="$(find_pr merged)"
	[ -z "$merged" ] || {
		echo "already merged: $merged"
		exit 0
	}
	pr="$(find_pr open)"
	if [ -n "$pr" ]; then
		echo "reusing $pr"
	else
		git ls-remote --exit-code --heads origin "$branch" >/dev/null 2>&1 || git push origin "HEAD:refs/heads/$branch"
		pr="$(gh pr create --repo "$repo" --head "$branch" --title "$title" --body "Opened by release-build.sh land-pr.")"
		echo "opened $pr"
	fi
	merge_and_wait "$repo" "$pr" "$timeout" "$poll" ""
	;;
land-bump)
	usage="usage: release-build.sh land-bump REPO BRANCH TITLE FILE RESULTS DATE RUN_SHA BASE"
	repo="${2:?$usage}"
	branch="${3:?$usage}"
	title="${4:?$usage}"
	file="${5:?$usage}"
	results="${6:?$usage}"
	day="${7:?$usage}"
	run_sha="${8:?$usage}"
	base="${9:?$usage}"
	timeout="${LAND_PR_TIMEOUT:-2400}"
	poll="${LAND_PR_POLL:-30}"
	main_record="$(gh api -H 'Accept: application/vnd.github.raw' "repos/$repo/contents/$file?ref=$base")" || {
		echo "cannot read $file at $base" >&2
		exit 1
	}
	expected="$(printf '%s' "$main_record" | "$(dirname "$0")/harness-compat.sh" batch-record "$results" "$day")"
	if [ "$expected" = "$main_record" ]; then
		echo "already recorded on main"
		exit 0
	fi
	tested_record="$(git rev-parse "$run_sha:$file")"
	base_record="$(git rev-parse "$base:$file")"
	if [ "$tested_record" != "$base_record" ]; then
		echo "record changed since the tested revision; rerun on main" >&2
		exit 1
	fi
	remote="$(git ls-remote --heads origin "refs/heads/$branch" 2>/dev/null | awk 'NR == 1 { print $1 }')" || remote=
	if [ -n "$remote" ]; then
		sha="$remote"
	else
		sha="$(git rev-parse HEAD)"
		git push origin "HEAD:refs/heads/$branch"
	fi
	pushed_record="$(gh api -H 'Accept: application/vnd.github.raw' "repos/$repo/contents/$file?ref=$sha")" || {
		echo "cannot read $file at $sha" >&2
		exit 1
	}
	printf '%s' "$pushed_record" | jq -es --argjson expected "$expected" 'length == 1 and .[0] == $expected' >/dev/null || {
		echo "refusing $branch at $sha: $file does not match the passing versions" >&2
		exit 1
	}
	verify_pr() {
		gh pr view "$1" --repo "$repo" --json state,baseRefName,headRefOid,isCrossRepository,headRepository,headRepositoryOwner,files |
			jq -e --arg repo "$repo" --arg sha "$sha" --arg file "$file" '
				.state == "OPEN" and .baseRefName == "main" and .isCrossRepository == false
				and ((.headRepositoryOwner.login + "/" + .headRepository.name) | ascii_downcase) == ($repo | ascii_downcase)
				and .headRefOid == $sha
				and ([.files[].path] == [$file])' >/dev/null
	}
	pr=
	for n in $(gh pr list --repo "$repo" --head "$branch" --state open --json number --jq '.[].number'); do
		if verify_pr "$n"; then
			pr="$n"
			echo "reusing #$n"
			break
		fi
		echo "skipping #$n: not a same-repo PR to main at $sha changing only $file" >&2
	done
	if [ -z "$pr" ]; then
		url="$(gh pr create --repo "$repo" --head "$branch" --base main --title "$title" --body "Opened by release-build.sh land-bump.")"
		pr="${url##*/}"
		echo "opened $url"
		verify_pr "$pr" || {
			echo "refusing to merge #$pr: not a same-repo PR to main at $sha changing only $file" >&2
			exit 1
		}
	fi
	bump_recheck() {
		git fetch -q origin main || {
			echo "cannot fetch main to recheck the tested revision" >&2
			return 1
		}
		"$(dirname "$0")/harness-compat.sh" tested-code "$run_sha" FETCH_HEAD "$file" || return 1
		[ "$(git rev-parse FETCH_HEAD)" = "$base" ] || {
			echo "base changed while waiting for checks" >&2
			return 1
		}
	}
	merge_and_wait "$repo" "$pr" "$timeout" "$poll" "$sha" 1 bump_recheck
	;;
bump-marketplaces)
	tag="${2:?usage: release-build.sh bump-marketplaces TAG}"
	echo "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || {
		echo "bump-marketplaces needs a final tag vX.Y.Z, got $tag" >&2
		exit 1
	}
	files="${CLAUDE_MARKETPLACE:-.claude-plugin/marketplace.json} ${CODEX_MARKETPLACE:-.agents/plugins/marketplace.json}"
	todo=
	for f in $files; do
		cur="$(sed -n 's/^[[:space:]]*"ref": "\(v[0-9.]*\)",\{0,1\}$/\1/p' "$f")"
		[ -n "$cur" ] && [ "$(echo "$cur" | wc -l)" -eq 1 ] || {
			echo "$f: need exactly one release-tag ref, found '$cur'" >&2
			exit 1
		}
		[ "$cur" = "$tag" ] && continue
		newer="$(awk -v a="${cur#v}" -v b="${tag#v}" 'BEGIN { split(a, x, "."); split(b, y, "."); for (i = 1; i <= 3; i++) if (x[i] + 0 != y[i] + 0) { print (x[i] + 0 > y[i] + 0) ? "cur" : "tag"; exit } }')"
		[ "$newer" != cur ] || {
			echo "$f: ref $cur is newer than $tag" >&2
			exit 1
		}
		todo="$todo $f"
	done
	[ -n "$todo" ] || {
		echo unchanged
		exit 0
	}
	for f in $todo; do
		sed "s|^\([[:space:]]*\"ref\": \"\)v[0-9.]*\(\"\)|\1$tag\2|" "$f" >"$f.tmp"
		mv "$f.tmp" "$f"
		echo "$f: ref -> $tag"
	done
	;;
check-identity)
	keychain="${2:?usage: release-build.sh check-identity KEYCHAIN}"
	matches="$(security find-identity -v -p codesigning "$keychain" 2>/dev/null | awk -F '"' 'NF > 2 && $2 == ENVIRON["APPLE_CODESIGN_IDENTITY"] { n++ } END { print n + 0 }')"
	[ "$matches" = 1 ] || {
		echo "expected exactly 1 valid codesigning identity matching APPLE_CODESIGN_IDENTITY in the temporary keychain, found $matches" >&2
		exit 1
	}
	;;
build)
	out="${2:?usage: release-build.sh build OUTDIR}"
	mkdir -p "$out"
	for arch in arm64 amd64; do
		CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$(stamp)" -o "$out/$NAME-$arch" ./cmd/crosstalk
	done
	lipo -create -output "$out/$NAME" "$out/$NAME-arm64" "$out/$NAME-amd64"
	rm "$out/$NAME-arm64" "$out/$NAME-amd64"
	archs="$(lipo -archs "$out/$NAME")"
	echo "archs: $archs"
	[ "$archs" = "x86_64 arm64" ] || [ "$archs" = "arm64 x86_64" ] || {
		echo "unexpected archs: $archs" >&2
		exit 1
	}
	;;
package)
	out="${2:?usage: release-build.sh package OUTDIR TAG}"
	tag="${3:?usage: release-build.sh package OUTDIR TAG}"
	got="$("$out/$NAME" version)"
	[ "$got" = "${tag#v}" ] || {
		echo "binary reports $got, want ${tag#v}" >&2
		exit 1
	}
	zip="$(asset "$tag").zip"
	rm -f "$out/$zip" "$out/$zip.sha256"
	(cd "$out" && ditto -c -k --norsrc "$NAME" "$zip")
	[ "$(unzip -Z1 "$out/$zip")" = "$NAME" ] || {
		echo "zip must contain exactly $NAME" >&2
		exit 1
	}
	(cd "$out" && shasum -a 256 "$zip" >"$zip.sha256" && shasum -a 256 -c "$zip.sha256")
	;;
build-linux)
	out="${2:?usage: release-build.sh build-linux OUTDIR}"
	mkdir -p "$out"
	for arch in amd64 arm64; do
		CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$(stamp)" -o "$out/$NAME-linux-$arch" ./cmd/crosstalk
	done
	;;
package-linux)
	out="${2:?usage: release-build.sh package-linux OUTDIR TAG}"
	tag="${3:?usage: release-build.sh package-linux OUTDIR TAG}"
	for arch in amd64 arm64; do
		tarball="$NAME-$tag-linux-$arch.tar.gz"
		stage="$(mktemp -d)"
		cp "$out/$NAME-linux-$arch" "$stage/$NAME"
		chmod 755 "$stage/$NAME"
		rm -f "$out/$tarball" "$out/$tarball.sha256"
		COPYFILE_DISABLE=1 tar -C "$stage" -czf "$out/$tarball" "$NAME"
		rm -rf "$stage"
		[ "$(tar -tzf "$out/$tarball")" = "$NAME" ] || {
			echo "tarball must contain exactly $NAME" >&2
			exit 1
		}
		(cd "$out" && shasum -a 256 "$tarball" >"$tarball.sha256" && shasum -a 256 -c "$tarball.sha256")
	done
	;;
*)
	echo "usage: release-build.sh check-tag TAG | ci-scope BASE HEAD | is-final TAG | formula TAG DIST DIST_LINUX | land-pr REPO BRANCH TITLE | land-bump REPO BRANCH TITLE FILE RESULTS DATE RUN_SHA BASE | bump-marketplaces TAG | check-identity KEYCHAIN | build OUTDIR | package OUTDIR TAG | build-linux OUTDIR | package-linux OUTDIR TAG" >&2
	exit 2
	;;
esac
