#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/package-common.sh"
package_common_init router "$@"
for command_name in go npm; do command -v "$command_name" >/dev/null 2>&1 || package_fail "$command_name is required"; done
(cd "$PACKAGE_ROOT_DIR/web" && npm install --no-audit --no-fund && npm run build)
build_dir="$PACKAGE_STAGE/build"
mkdir -p "$build_dir"
target_os="${GOOS:-linux}"
target_arch="${GOARCH:-amd64}"
binary_name=router
if [[ "$target_os" == windows ]]; then binary_name=router.exe; fi
(cd "$PACKAGE_ROOT_DIR" && CGO_ENABLED="${CGO_ENABLED:-0}" GOOS="$target_os" GOARCH="$target_arch" go build -trimpath -ldflags "-X github.com/yeying-community/router/common.Version=v${PACKAGE_VERSION}" -o "$build_dir/$binary_name" ./cmd/router)
package_make_root router-service
mkdir -p "$PACKAGE_DIR/build"
install -m 0755 "$build_dir/$binary_name" "$PACKAGE_DIR/build/$binary_name"
for file in config.yaml.template config.gateway.yaml.template .env.template; do [[ ! -f "$PACKAGE_ROOT_DIR/$file" ]] || cp "$PACKAGE_ROOT_DIR/$file" "$PACKAGE_DIR/"; done
package_copy_scripts "$PACKAGE_DIR/scripts"
package_strip_build_files "$PACKAGE_DIR"
package_finish_artifact service router

package_make_root router-web
PACKAGE_HEALTH_PATH=/index.html
cp -R "$PACKAGE_ROOT_DIR/web/dist/." "$PACKAGE_DIR/"
package_finish_artifact static
package_finish
