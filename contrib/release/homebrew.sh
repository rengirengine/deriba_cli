#!/bin/sh
# Writes the two files of the Homebrew tap: the formula deriba for the command line, and the cask deriba-app
# for the app.
#
#   sh contrib/release/homebrew.sh 1.0.0 rengirengine/homebrew-tap dist ../homebrew-tap
#
# The arguments are the version, the public GitHub repository of the release, the directory with the release
# files, and the directory of the tap. The release files are the three archives from
# contrib/release/package.sh and the disk image from Website/build.sh in deriba_macos.
set -eu
if [ $# -ne 4 ]; then
  echo "usage: homebrew.sh VERSION OWNER/REPOSITORY DIST TAP" >&2
  exit 2
fi
version=$1
homepage=https://github.com/$2
address=$homepage/releases/download/v$version
dist=$3
tap=$4

sum_of() {
  if [ ! -f "$dist/$1" ]; then
    echo "the release file $dist/$1 does not exist" >&2
    exit 1
  fi
  shasum -a 256 "$dist/$1" | cut -d ' ' -f 1
}
macos_sum=$(sum_of "deriba-$version-darwin-arm64.tar.gz")
linux_intel_sum=$(sum_of "deriba-$version-linux-amd64.tar.gz")
linux_arm_sum=$(sum_of "deriba-$version-linux-arm64.tar.gz")
image_sum=$(sum_of "Deriba-$version.dmg")

mkdir -p "$tap/Formula" "$tap/Casks"
cat >"$tap/Formula/deriba.rb" <<END
class Deriba < Formula
  desc "Monitor the internet connection and repair common problems"
  homepage "$homepage"
  version "$version"

  on_macos do
    depends_on arch: :arm64
    on_arm do
      url "$address/deriba-$version-darwin-arm64.tar.gz"
      sha256 "$macos_sum"
    end
  end
  on_linux do
    on_intel do
      url "$address/deriba-$version-linux-amd64.tar.gz"
      sha256 "$linux_intel_sum"
    end
    on_arm do
      url "$address/deriba-$version-linux-arm64.tar.gz"
      sha256 "$linux_arm_sum"
    end
  end

  # Homebrew must not change the paths in these programs, because that breaks their signatures.
  skip_clean "lib"

  def install
    bin.install "bin/deriba"
    lib.install Dir["lib/*"]
    share.install Dir["share/*"]
  end

  def caveats
    <<~TEXT
      The recorder measures your internet connection in the background. To start
      it now and at every login, run:
        deriba service install
      To display the state of your connection and, on Macs, repair problems, run:
        deriba
    TEXT
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/deriba version")
  end
end
END
cat >"$tap/Casks/deriba-app.rb" <<END
cask "deriba-app" do
  version "$version"
  sha256 "$image_sum"

  url "$homepage/releases/download/v#{version}/Deriba-#{version}.dmg"
  name "Deriba"
  desc "Monitor the internet connection and repair common problems"
  homepage "$homepage"

  depends_on arch: :arm64
  depends_on macos: :tahoe

  app "Deriba.app"

  # Homebrew also runs "uninstall" during an update, which removes the login service.
  # The newer postflight_steps run in a sandbox, in which deriba cannot install the service.
  postflight do
    setting = lambda do |name|
      system_command("/usr/bin/defaults",
                     args: ["read", "org.deriba.Deriba", name], must_succeed: false, print_stderr: false).stdout.strip
    end
    if setting.call("expectsLoginService") == "1"
      address = setting.call("metricsAddress")
      system_command "#{appdir}/Deriba.app/Contents/Resources/deriba/bin/deriba",
                     args:         ["service", "install", *(["--metrics-address", address] unless address.empty?)],
                     must_succeed: false
    end
  end

  uninstall quit:   "org.deriba.Deriba",
            script: {
              executable:   "#{appdir}/Deriba.app/Contents/Resources/deriba/bin/deriba",
              args:         ["service", "uninstall"],
              must_succeed: false,
            }

  # The helper ends temporary repairs before it removes itself. Homebrew stops if the program of
  # a script does not exist, so the shell checks for it.
  zap script: {
        executable:   "/bin/sh",
        args:         [
          "-c", "h=/Library/PrivilegedHelperTools/org.deriba.helper; [ ! -x \$h ] || \$h helper uninstall"
        ],
        sudo:         true,
        must_succeed: false,
      },
      trash:  [
        "~/.config/deriba",
        "~/.local/share/deriba",
        "~/.local/state/deriba",
        "~/Library/Preferences/org.deriba.Deriba.plist",
      ]

  caveats <<~TEXT
    The helper is a small background program with administrator rights that makes
    repairs. If you installed the helper, remove it before you uninstall the app:
      sudo /Library/PrivilegedHelperTools/org.deriba.helper helper uninstall
    \`brew uninstall --zap\` deletes the app together with the helper, your settings
    and your measurements.
  TEXT
end
END
echo "wrote $tap/Formula/deriba.rb and $tap/Casks/deriba-app.rb"
