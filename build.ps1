# build.ps1 - PowerShell build script for Forge (Windows alternative to Makefile)
#
# Usage:
#   .\build.ps1 deps     - one-time: clone & build QuickJS
#   .\build.ps1 build    - compile forge binary
#   .\build.ps1 run      - run examples/hello.ts
#   .\build.ps1 dev      - run with hot-reload
#   .\build.ps1 test     - run Go unit tests
#   .\build.ps1 bench    - cold-start micro-benchmark
#   .\build.ps1 clean    - remove build artifacts
#   .\build.ps1 help     - show available targets
#
# Prerequisites:
#   - Go 1.23+ (https://go.dev/dl/)
#   - TDM-GCC or MinGW-w64 (https://jmeubank.github.io/tdm-gcc/)
#   - Git (https://git-scm.com/download/win)
#   - PowerShell 5.1+ (bundled with Windows 10+)
#
# If `make` is also installed (via MSYS2), you can use the Makefile instead.
# This script exists so Windows users don't need MSYS2.

param(
    [Parameter(Position=0)]
    [ValidateSet("deps","build","run","dev","test","bench","clean","help")]
    [string]$Target = "build"
)

$ErrorActionPreference = "Stop"
$BINARY = "bin/forge.exe"
$QUICKJS_DIR = "deps/quickjs"
$QUICKJS_LIB = "$QUICKJS_DIR/libquickjs.a"
# bellard/quickjs has no tags, so pin an immutable commit instead of master
# to keep builds reproducible (same ref as the Makefile). Update intentionally.
$QUICKJS_REF = "84e723f1ace5e3823cef8149dd0f890fe74b77ce"

function Invoke-Deps {
    # Native tools (gcc, ar, make) write warnings to stderr. With
    # $ErrorActionPreference = "Stop" PowerShell turns the first stderr line
    # into a terminating NativeCommandError, so failures are checked through
    # $LASTEXITCODE instead and stderr is allowed through.
    $prevErrorAction = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        if (-not (Test-Path "$QUICKJS_DIR/.git")) {
            New-Item -ItemType Directory -Force deps | Out-Null
            Write-Host "[deps] Initializing QuickJS at $QUICKJS_REF..."
            git init -q $QUICKJS_DIR
            git -C $QUICKJS_DIR remote add origin https://github.com/bellard/quickjs.git
            if ($LASTEXITCODE -ne 0) {
                throw "git init failed. Is git installed and in PATH?"
            }
        }
        Write-Host "[deps] Fetching QuickJS $QUICKJS_REF..."
        git -C $QUICKJS_DIR fetch -q --depth=1 origin $QUICKJS_REF
        if ($LASTEXITCODE -ne 0) {
            throw "git fetch failed. Is git installed and in PATH?"
        }
        git -C $QUICKJS_DIR checkout -q --detach $QUICKJS_REF
        if ($LASTEXITCODE -ne 0) {
            throw "git checkout failed. Is git installed and in PATH?"
        }
        Write-Host "[deps] Building libquickjs.a (~30s)..."
        Push-Location $QUICKJS_DIR
        try {
            $env:CFLAGS = "-O2 -fPIC -Wall"
            # Check if `make` is available (MSYS2 or Git Bash make)
            $makeCmd = Get-Command make -ErrorAction SilentlyContinue
            if ($makeCmd) {
                make libquickjs.a
                if ($LASTEXITCODE -ne 0) { throw "make failed inside QuickJS" }
            } else {
                Invoke-GccDeps
            }
        } finally {
            Pop-Location
        }
        Write-Host "[deps] Done: $QUICKJS_LIB"
    } finally {
        $ErrorActionPreference = $prevErrorAction
    }
}

# Invoke-GccDeps compiles QuickJS with gcc when `make` is unavailable.
# It mirrors the QJS_LIB_OBJS list in QuickJS' Makefile, including the intl/
# and temporal/ sources that this QuickJS version builds by default
# (CONFIG_TEMPORAL_INTL=y). Leaving them out links fine but fails at runtime
# with undefined Intl/Temporal symbols.
function Invoke-GccDeps {
    Write-Host "[deps] 'make' not found - invoking gcc directly."
    $srcFiles = @(
        "quickjs.c", "dtoa.c", "libregexp.c", "libunicode.c",
        "cutils.c", "quickjs-libc.c"
    )
    foreach ($sub in @("intl", "temporal")) {
        $srcFiles += Get-ChildItem -Path $sub -Filter *.c |
            ForEach-Object { "$sub/$($_.Name)" }
    }
    $objDir = ".obj"
    if (-not (Test-Path $objDir)) { New-Item -ItemType Directory $objDir | Out-Null }

    # CONFIG_VERSION must expand to a C string literal. PowerShell 5.1 strips
    # the quotes out of `-DCONFIG_VERSION="x"` when it builds the native
    # command line, so the value is injected with a generated header instead.
    $version = (Get-Content VERSION -Raw).Trim()
    $versionHeader = "$objDir/forge-qjs-version.h"
    Set-Content -LiteralPath $versionHeader -Encoding ASCII `
        -Value "#define CONFIG_VERSION `"$version`""

    $cflags = @(
        "-O2", "-g", "-fPIC", "-fwrapv", "-Wall",
        "-Wno-array-bounds", "-Wno-format-truncation", "-Wno-infinite-recursion",
        "-D_GNU_SOURCE", "-D__USE_MINGW_ANSI_STDIO", "-DCONFIG_TEMPORAL_INTL",
        "-I.", "-Iintl", "-Itemporal", "-include", "./$versionHeader"
    )
    $objs = @()
    foreach ($src in $srcFiles) {
        $base = [System.IO.Path]::GetFileNameWithoutExtension($src)
        $obj = "$objDir/$base.o"
        & gcc @cflags -c $src -o $obj
        if ($LASTEXITCODE -ne 0) { throw "gcc failed on $src" }
        $objs += $obj
    }
    # Create static library
    & ar rcs libquickjs.a $objs
    if ($LASTEXITCODE -ne 0) { throw "ar rcs failed" }
}

# Copy-WinPthread places libwinpthread-1.dll next to the binary.
#
# MinGW links the thread runtime dynamically, so forge.exe needs
# libwinpthread-1.dll at load time (it is not part of Windows, unlike the UCRT).
# Copying it next to the executable means `.\bin\forge.exe` works from a plain
# shell that has no MinGW directory on PATH.
function Copy-WinPthread {
    $gcc = Get-Command gcc -ErrorAction SilentlyContinue
    if (-not $gcc) { return }
    $dll = Join-Path (Split-Path $gcc.Source -Parent) "libwinpthread-1.dll"
    if (-not (Test-Path $dll)) { return }
    $dest = Split-Path $BINARY -Parent
    Copy-Item -LiteralPath $dll -Destination $dest -Force
    Write-Host "[build] Copied $(Split-Path $dll -Leaf) next to the binary"
}

switch ($Target) {
    "deps"  { Invoke-Deps }
    "build" {
        if (-not (Test-Path $QUICKJS_LIB)) { Invoke-Deps }
        Write-Host "[build] Compiling forge binary with cgo..."
        $env:CGO_ENABLED = "1"
        go build -o $BINARY ./cmd/forge
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
        Copy-WinPthread
        Write-Host "[build] Done: $BINARY"
    }
    "run" {
        if (-not (Test-Path $BINARY)) { . $PSCommandPath build }
        & $BINARY run examples/hello.ts
    }
    "dev" {
        if (-not (Test-Path $BINARY)) { . $PSCommandPath build }
        & $BINARY dev examples/hello.ts
    }
    "test" {
        $env:CGO_ENABLED = "1"
        go test -v ./...
    }
    "bench" {
        if (-not (Test-Path $BINARY)) { . $PSCommandPath build }
        Write-Host "[bench] Cold-start micro-benchmark (10 runs)..."
        1..10 | ForEach-Object {
            $sw = [System.Diagnostics.Stopwatch]::StartNew()
            & $BINARY version | Out-Null
            $sw.Stop()
            Write-Host ("{0:N1} ms" -f $sw.Elapsed.TotalMilliseconds)
        }
    }
    "clean" {
        Remove-Item -Recurse -Force bin -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $QUICKJS_DIR -ErrorAction SilentlyContinue
        Write-Host "[clean] Done"
    }
    "help" {
        Write-Host "Forge - available targets:"
        Write-Host "  .\build.ps1 deps   - clone & build QuickJS"
        Write-Host "  .\build.ps1 build  - compile forge binary"
        Write-Host "  .\build.ps1 run    - run examples/hello.ts"
        Write-Host "  .\build.ps1 dev    - run with hot-reload"
        Write-Host "  .\build.ps1 test   - run Go tests"
        Write-Host "  .\build.ps1 bench  - micro-benchmark cold start"
        Write-Host "  .\build.ps1 clean  - remove build artifacts"
    }
}
