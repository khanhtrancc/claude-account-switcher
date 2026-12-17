# Packaging

## Scoop

`scoop/claude-account-switcher.json` installs the Windows release as the command
`claude-account-switcher`. Scoop reads it straight from this repository:

```
scoop install https://raw.githubusercontent.com/SnlperStripes/claude-account-switcher/main/packaging/scoop/claude-account-switcher.json
```

To bump it after a release, let Scoop's own `checkver` find the new tag and
fill in the version, the URL and the hash from the release's `.sha256` file:

```powershell
& "$(scoop prefix scoop)\bin\checkver.ps1" -App claude-account-switcher -Dir packaging/scoop -Update
```

Or by hand: change `version`, the version in `url`, and `hash` (the first word
of the release's `claude-account-switcher-windows-amd64.exe.sha256`).
Someone who installed from the URL picks the new version up with
`scoop update claude-account-switcher`.

## winget

`winget/manifests/` mirrors the layout of [microsoft/winget-pkgs](https://github.com/microsoft/winget-pkgs).
To publish a release:

1. Copy the version folder, bump `PackageVersion`, `ReleaseDate`, the URLs and `InstallerSha256`
   (the hash is in the release's `.sha256` file, upper case).
2. Check it locally:
   ```bash
   winget validate packaging/winget/manifests/s/SnlperStripes/ClaudeAccountSwitcher/<version>
   ```
3. Open a pull request to microsoft/winget-pkgs with the same folder, or let
   [`wingetcreate update`](https://github.com/microsoft/winget-create) do steps 1 and 3.
