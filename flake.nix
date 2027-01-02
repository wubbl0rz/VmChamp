{
  description = "VmChamp sandboxed VMs and containers";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { nixpkgs, ... }:
    let
      inherit (nixpkgs) lib;

      # tools/release.sh writes the newest "## v… — DATE" before tagging.
      release = lib.findFirst (lib.hasPrefix "## v") (throw "No VmChamp release in CHANGELOG.md") (
        lib.splitString "\n" (lib.fileContents ./CHANGELOG.md)
      );
      tag = builtins.elemAt (lib.splitString " " release) 1;
      version = lib.removePrefix "v" tag;

      hosts = {
        x86_64-linux = {
          bundle = ./tools/qemu-static/vmassets-amd64.sha256;
          viewer = ./tools/viewer-static/viewer-amd64.sha256;
          tcg = ./tools/qemu-static/vmassets-tcg-arm64.sha256;
        };
        aarch64-linux = { }; # Containers only.
        aarch64-darwin = {
          bundle = ./tools/vmassets-darwin/vmassets-darwin-arm64.sha256;
          guest = true;
        };
      };
      systems = builtins.attrNames hosts;

      # A path: flake can include ignored files left behind by build.sh.
      src = lib.cleanSourceWith {
        src = lib.cleanSource ./.;
        filter =
          path: _:
          !(builtins.elem (lib.removePrefix "${toString ./.}/" path) [
            "build"
            "vmchamp"
            "cmd/vmchamp/vmchamp"
            "internal/engine/guestbin"
            "internal/engine/vmassets"
            "internal/engine/viewer"
          ]);
      };

      fetchBundle =
        pkgs: record:
        let
          fields = builtins.match "([0-9a-f]{64})[[:space:]]+([a-z0-9-]+[.]tar[.]xz)" (
            lib.fileContents record
          );
          name = builtins.elemAt fields 1;
        in
        if fields == null then
          throw "Invalid VmChamp bundle checksum in ${baseNameOf record}"
        else
          pkgs.fetchurl {
            inherit name;
            url = "https://github.com/wubbl0rz/VmChamp/releases/download/${tag}/${name}";
            sha256 = builtins.head fields;
          };
    in
    {
      packages = lib.mapAttrs (
        system: host:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          installBundle =
            dir: record:
            let
              bundle = fetchBundle pkgs record;
            in
            ''
              install -Dm644 ${bundle} internal/engine/${dir}/${bundle.name}
            '';
          embedGuest = (host.guest or false) || host ? tcg;

          vmchamp = pkgs.buildGoModule {
            pname = "vmchamp";
            inherit version src;
            # After dependency changes, nix build .#vmchamp.goModules reports the new hash.
            goSum = ./go.sum;
            vendorHash = "sha256-Sb5ae5F7bybZLTQCpIagFvH0DqXsmQY+1bPR7BeSe6Q=";

            subPackages = [ "cmd/vmchamp" ];
            env.CGO_ENABLED = 0;
            ldflags = [ "-X github.com/wubbl0rz/VmChamp/internal/version.release=${version}" ];
            tags =
              lib.optional (host ? bundle) "vmassets"
              ++ lib.optional (host ? viewer) "viewer"
              ++ lib.optional (host ? tcg) "arm64tcg"
              ++ lib.optional (host.guest or false) "guestbin";
            nativeBuildInputs = lib.optional embedGuest pkgs.xz;

            postConfigure =
              lib.optionalString (host ? bundle) (installBundle "vmassets" host.bundle)
              + lib.optionalString (host ? viewer) (installBundle "viewer" host.viewer)
              + lib.optionalString (host ? tcg) (installBundle "vmassets" host.tcg)
              + lib.optionalString embedGuest ''
                mkdir -p internal/engine/guestbin
                guest=internal/engine/guestbin/vmchamp-linux-arm64
                GOOS=linux GOARCH=arm64 go build -ldflags "''${ldflags[*]}" -o "$guest" ./cmd/vmchamp
                xz -9 "$guest"
              '';

            # Host integration tests require tools and permissions outside the sandbox.
            checkFlags = [ "-run=^Test(ManPage|GuideUsage|EnvironmentGuide)" ];

            postInstall = ''
              install -Dm644 -t "$out/share/licenses/vmchamp" LICENSE THIRD-PARTY-GO.txt
            '';

            meta = {
              description = "Sandboxed virtual machines and containers for projects";
              homepage = "https://github.com/wubbl0rz/VmChamp";
              license = lib.licenses.gpl3Only;
              mainProgram = "vmchamp";
              platforms = systems;
            };
          };
        in
        {
          inherit vmchamp;
          default = vmchamp;
        }
      ) hosts;
    };
}
