{
  description = "VmChamp sandboxed VMs and containers";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;
      hosts = {
        x86_64-linux = {
          bundle = ./tools/qemu-static/vmassets-amd64.sha256;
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
            url = "https://github.com/wubbl0rz/VmChamp/releases/latest/download/${name}";
            sha256 = builtins.head fields;
          };
    in
    {
      packages = lib.mapAttrs (
        system: host:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          bundle = fetchBundle pkgs host.bundle;
          embedGuest = host.guest or false;

          vmchamp = pkgs.buildGoModule {
            pname = "vmchamp";
            version = self.shortRev or self.dirtyShortRev or "dev";
            inherit src;
            vendorHash = "sha256-Z5YjfII1xHdHsm+f/s6guCzUfsoduIVVaO3BBDueqqc=";

            subPackages = [ "cmd/vmchamp" ];
            env.CGO_ENABLED = 0;
            tags = lib.optional (host ? bundle) "vmassets" ++ lib.optional embedGuest "guestbin";
            nativeBuildInputs = lib.optional embedGuest pkgs.xz;

            postConfigure =
              lib.optionalString (host ? bundle) ''
                install -Dm644 ${bundle} internal/engine/vmassets/${bundle.name}
              ''
              + lib.optionalString embedGuest ''
                mkdir -p internal/engine/guestbin
                guest=internal/engine/guestbin/vmchamp-linux-arm64
                GOOS=linux GOARCH=arm64 go build -o "$guest" ./cmd/vmchamp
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
