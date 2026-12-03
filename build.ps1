$out = Join-Path $PSScriptRoot 'build'
New-Item -ItemType Directory -Force $out | Out-Null
go build -v -ldflags '-H windowsgui' -o (Join-Path $out 'Claude Switcher.exe') . 2>&1
if ($LASTEXITCODE -eq 0) { Invoke-Item $out }
