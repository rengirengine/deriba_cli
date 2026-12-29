# Releases

The examples use version 1.0.0. The repositories `deriba_cli`, `deriba_macos` and `deriba_cloud` are in the same directory, and the commands start in `deriba_cli`.

## Before the first release

1. **Stop the old mirror.** Open Settings, Repository, Mirroring repositories in the GitLab project `rengarenk/retrospec`, and delete any mirror to GitHub. It would overwrite the commits on GitHub.

2. **Create the repositories on GitHub.** Each one begins with a single commit without the earlier history. Check out the branch with the finished work, `continuous` in `deriba_cli` and `deriba_macos`, and commit everything. The first command applies to `deriba_cli` only:

   ```sh
   git remote rename origin gitlab
   git branch -m main before
   git branch main "$(git commit-tree 'HEAD^{tree}' -m 'Deriba')"
   git switch main
   gh repo create rengirengine/deriba_cli --private --source . --remote origin
   git push -u origin main
   ```

   Never push the other branches or earlier tags. Skip this step for repositories whose `origin` is already on GitHub.

3. **Allow the other repositories to read `deriba_cli`.** Create a fine-grained personal access token on GitHub for this repository with read-only access to Contents, and note its expiration date:

   ```sh
   gh secret set DERIBA_READ_TOKEN --repo rengirengine/deriba_macos
   gh secret set DERIBA_READ_TOKEN --repo rengirengine/deriba_cloud
   ```

4. **Start the new mirror.** Create three empty private projects on GitLab and an access token with the scope `write_repository`. Repeat these commands for each repository:

   ```sh
   gh secret set GITLAB_TOKEN --repo rengirengine/deriba_cli
   gh variable set GITLAB_REPOSITORY --repo rengirengine/deriba_cli --body rengarenk/deriba_cli
   ```

5. **Store the Apple certificates** as secrets of `deriba_cli`. They require a paid developer account. Without them, macOS blocks the downloaded files.

   | Secret | Content |
   |---|---|
   | `APPLE_DEVELOPER_ID_CERTIFICATE_P12_BASE64` | both Developer ID certificates (Application and Installer) in one `.p12` file: `base64 -i certificates.p12` |
   | `APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD` | the password of this file |
   | `APPLE_SIGNING_IDENTITY` | `Developer ID Application: Your Name (TEAMID)` |
   | `APPLE_INSTALLER_IDENTITY` | `Developer ID Installer: Your Name (TEAMID)` |
   | `APPLE_NOTARY_KEY_P8_BASE64` | the App Store Connect API key: `base64 -i AuthKey_ID.p8` |
   | `APPLE_NOTARY_KEY_ID` | the ID of the key |
   | `APPLE_NOTARY_ISSUER_ID` | the issuer ID, shown above the list of keys |

6. **Set the shop** if you sell the app on the website. `docs/RUNNING.md` in `deriba_cloud` explains how to create the keys. Without these variables, Deriba does not check licenses:

   ```sh
   gh variable set DERIBA_LICENSE_PUBLIC_KEY --repo rengirengine/deriba_cli --body PUBLIC_KEY
   gh variable set DERIBA_WEBSITE --repo rengirengine/deriba_cli --body example.com
   ```

7. **Turn on Dependabot alerts** in the settings of each repository.

## Each release

1. **Push a tag** after the tests of `main` have passed. A tag with a hyphen, such as `v1.0.0-rc.1`, creates a test release. If `plugins/deriba` changed, increase its version in both `plugin.json` files first.

   ```sh
   git tag v1.0.0
   git push origin v1.0.0
   ```

2. **Test the draft:**

   ```sh
   gh release download v1.0.0 --dir dist
   tar -C dist -xzf dist/deriba-1.0.0-darwin-arm64.tar.gz
   dist/deriba-1.0.0-darwin-arm64/bin/deriba doctor
   ```

3. **Build the disk image of the app** with the certificate in your keychain. If you sell the app, write `DERIBA_WEBSITE = example.com` into `AppStore/Local.xcconfig` in `deriba_macos` first.

   ```sh
   export SIGNING_IDENTITY="Developer ID Application: Your Name (TEAMID)"
   export NOTARY_KEY_PATH=~/AuthKey_ID.p8 NOTARY_KEY_ID=ID NOTARY_ISSUER_ID=ISSUER
   VERSION=1.0.0 ../deriba_macos/Website/build.sh dist/deriba-1.0.0-darwin-arm64 dist
   sh ../deriba_macos/Website/test.sh dist/Deriba-1.0.0.dmg
   gh release upload v1.0.0 dist/Deriba-1.0.0.dmg
   ```

4. **Write the release notes and publish the draft.**

5. **Tag the other repositories.** Write your name, address and e-mail into `web/operator.json` in `deriba_cloud` before the first release.

6. **Copy the files to the server**, and follow `infra/README.md` in `deriba_cloud`:

   ```sh
   mkdir -p ../deriba_cloud/downloads
   cp dist/Deriba-1.0.0.dmg ../deriba_cloud/downloads/Deriba.dmg
   cp dist/Deriba-1.0.0.pkg ../deriba_cloud/downloads/Deriba.pkg
   ```

7. **Download the app and the package** in a browser on another Mac, and open them.

## Build locally

```sh
VERSION=1.0.0 sh ci/archive.sh
```

This command builds the archive for your computer. `contrib/macos/package/build.sh` builds the package for companies from it. Without a Developer ID Installer certificate and a notarization, macOS blocks the downloaded package:

```sh
INSTALLER_IDENTITY="Developer ID Installer: Name (TEAMID)" \
NOTARY_KEY_PATH=AuthKey_ID.p8 NOTARY_KEY_ID=ID NOTARY_ISSUER_ID=ISSUER \
  sh contrib/macos/package/build.sh dist/deriba-1.0.0-darwin-arm64 dist/Deriba-1.0.0.pkg
```

## Homebrew

Homebrew requires a public repository, such as `rengirengine/homebrew-tap`, with a release that contains the same files:

```sh
sh contrib/release/homebrew.sh 1.0.0 rengirengine/homebrew-tap dist ../homebrew-tap
git -C ../homebrew-tap add Formula Casks
git -C ../homebrew-tap commit -m "Deriba 1.0.0"
git -C ../homebrew-tap push
gh release create v1.0.0 --repo rengirengine/homebrew-tap dist/deriba-1.0.0-*.tar.gz dist/Deriba-1.0.0.dmg
```

Users install the command line with `brew install rengirengine/tap/deriba` and the app with `brew install --cask rengirengine/tap/deriba-app`.

## App Store

[The App Store app](app-store.md) describes how to build and embed the programs. `sh AppStore/archive.sh` in `deriba_macos` then lists everything that is missing and creates the file for the upload. `AppStore/Listing.md` contains the texts for App Store Connect.
