#!/bin/bash
# Copyright 2024 Alexandre Mahdhaoui
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -euo pipefail

LOCKFILE="/tmp/add-license-headers.lock"
exec 200>"$LOCKFILE"
flock -x 200

GENERATED_FILES=$(find ./pkg/generated -name 'zz_generated.oapi-codegen.go' 2>/dev/null || true)

for file in $GENERATED_FILES; do
    if ! head -1 "$file" | grep -q "^// Copyright"; then
        echo "Adding license header to: $file"
        tmpfile=$(mktemp)
        cat ./hack/boilerplate.go.txt "$file" > "$tmpfile"
        mv "$tmpfile" "$file"
    fi
done

echo "License headers added to generated files"
