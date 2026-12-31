#!/usr/bin/env bash
set +x
set -euo pipefail

umask 077
root=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cd -- "$root"

mode="${1:-dev}"
if [[ "$#" -gt 1 || ( "$mode" != "dev" && "$mode" != "stack" ) ]]; then
  printf '%s\n' "Usage: scripts/dev.sh [stack]" >&2
  exit 1
fi

run_dir=""
server_pid=""
desktop_pid=""
cleaning=0

cleanup() {
  local status="${1:-$?}"
  [[ "$cleaning" == "1" ]] && return 0
  cleaning=1
  trap - EXIT INT TERM HUP
  set +e
  [[ "$desktop_pid" =~ ^[0-9]+$ ]] && kill -TERM "$desktop_pid" 2>/dev/null || true
  if [[ "$server_pid" =~ ^[0-9]+$ ]] && kill -0 "$server_pid" 2>/dev/null; then
    kill -TERM -"$server_pid" 2>/dev/null || kill -TERM "$server_pid" 2>/dev/null || true
    for _ in {1..40}; do
      kill -0 "$server_pid" 2>/dev/null || break
      sleep 0.1
    done
    kill -0 "$server_pid" 2>/dev/null && { kill -KILL -"$server_pid" 2>/dev/null || kill -KILL "$server_pid" 2>/dev/null || true; }
  fi
  [[ -n "$run_dir" && -d "$run_dir" ]] && rm -rf "$run_dir"
  exit "$status"
}

check_native() {
  case "$(uname -s)" in
    Darwin)
      xcode-select -p >/dev/null 2>&1 && xcrun --find clang >/dev/null 2>&1 || {
        printf '%s\n' "Install Xcode Command Line Tools first: xcode-select --install" >&2
        return 1
      }
      local sdk
      sdk=$(xcrun --sdk macosx --show-sdk-path 2>/dev/null || true)
      [[ -n "$sdk" && -d "$sdk/System/Library/Frameworks/AppKit.framework" ]] || {
        printf '%s\n' "macOS AppKit SDK is missing. Run: xcode-select --install" >&2
        return 1
      }
      ;;
    Linux)
      command -v pkg-config >/dev/null 2>&1 && pkg-config --exists 'gtk4 >= 4.14' pango pangocairo 2>/dev/null || {
        printf '%s\n' "Linux builds require pkg-config, GTK 4.14+, Pango, and PangoCairo development headers." >&2
        return 1
      }
      ;;
    *)
      printf '%s\n' "Unsupported host OS for scripts/dev.sh." >&2
      return 1
      ;;
  esac
  command -v nsh >/dev/null 2>&1 || { printf '%s\n' "nsh is not on PATH. Run: mise install" >&2; return 1; }
  command -v cargo >/dev/null 2>&1 || { printf '%s\n' "cargo is not on PATH (needed by nsh-icon crates)." >&2; return 1; }
}

port_busy() {
  perl -MSocket -e '
    my $p = shift;
    socket(my $s, PF_INET, SOCK_STREAM, getprotobyname("tcp")) or exit 2;
    bind($s, pack_sockaddr_in($p, inet_aton("127.0.0.1"))) or exit($!{EADDRINUSE} ? 0 : 2);
    close $s; exit 1;
  ' "$1"
}

resolve_auth() {
  local dest="$run_dir/auth.env" saved="$root/.env.local"
  [[ -L "$saved" ]] && { printf '%s\n' "Refusing symlinked .env.local." >&2; exit 1; }
  perl -e '
    use strict; use warnings;
    my ($dest, $saved) = @ARGV;
    my $c = $ENV{PHILO_AUTH_CREDENTIALS} // ""; my $t = $ENV{PHILO_ACTOR_TOKEN} // "";
    s/\A\s+|\s+\z//g for ($c, $t);
    sub parse_c {
      my @o;
      for (split /,/, ($_[0] // "")) {
        s/\A\s+|\s+\z//g; next if $_ eq "";
        my @f = split /\|/, $_, -1;
        die "fmt\n" if @f != 3 || grep { $_ eq "" || /\s/ } @f;
        push @o, \@f;
      }
      die "fmt\n" if !@o; return @o;
    }
    if ($c ne "" || $t ne "") {
      if ($c ne "" && $t ne "") { die "mismatch\n" unless grep { $_->[0] eq $t } parse_c($c); }
      elsif ($c ne "") { $t = (parse_c($c))[0][0]; }
      else { die "fmt\n" if $t =~ /[\s|,]/; $c = "$t|local-actor|local-owner"; parse_c($c); }
    } elsif (-f $saved) {
      die "sym\n" if -l $saved;
      open my $fh, "<", $saved or die "read\n";
      while (<$fh>) {
        chomp;
        $c = $1 if /\APHILO_AUTH_CREDENTIALS=(.*)\z/;
        $t = $1 if /\APHILO_ACTOR_TOKEN=(.*)\z/;
      }
      close $fh;
      my @e = eval { parse_c($c) };
      die "saved\n" if $@ || !@e || !grep { $_->[0] eq $t } @e;
    } else {
      open my $r, "<", "/dev/urandom" or die "rng\n";
      read($r, my $b, 16) == 16 or die "rng\n"; close $r;
      $t = unpack("H*", $b); $c = "$t|local-actor|local-owner";
      my $tmp = "$saved.tmp.$$"; die "sym\n" if -e $tmp || -l $saved;
      open my $o, ">", $tmp or die "write\n"; chmod 0600, $tmp;
      print $o "PHILO_AUTH_CREDENTIALS=$c\nPHILO_ACTOR_TOKEN=$t\n"; close $o or die "write\n";
      rename $tmp, $saved or die "rename\n"; chmod 0600, $saved;
    }
    open my $d, ">", $dest or die "dest\n"; chmod 0600, $dest;
    print $d "PHILO_AUTH_CREDENTIALS=$c\nPHILO_ACTOR_TOKEN=$t\n"; close $d or die "dest\n";
  ' "$dest" "$saved"
}

check_native
if [[ "$mode" == "dev" ]]; then
  exec env -u PHILO_AUTH_CREDENTIALS -u PHILO_DATABASE_URL -u PHILO_DATA_DIR \
    nsh dev "$root/desktop"
fi

command -v go >/dev/null 2>&1 || { printf '%s\n' "go is not on PATH." >&2; exit 1; }
if port_busy 8080; then
  printf '%s\n' "Port 8080 on 127.0.0.1 is already in use." >&2
  exit 1
fi

data_dir="$root/.philo-dev-data"
[[ -L "$data_dir" ]] && { printf '%s\n' "Refusing symlinked .philo-dev-data." >&2; exit 1; }
mkdir -p "$data_dir" && chmod 700 "$data_dir"

trap 'cleanup $?' EXIT
trap 'cleanup 130' INT
trap 'cleanup 143' TERM
trap 'cleanup 129' HUP

run_dir=$(mktemp -d "${TMPDIR:-/tmp}/philo-stack.XXXXXX")
chmod 700 "$run_dir"
resolve_auth

auth_creds="" auth_token=""
while IFS= read -r line || [[ -n "$line" ]]; do
  case "$line" in
    PHILO_AUTH_CREDENTIALS=*) auth_creds="${line#PHILO_AUTH_CREDENTIALS=}" ;;
    PHILO_ACTOR_TOKEN=*) auth_token="${line#PHILO_ACTOR_TOKEN=}" ;;
  esac
done <"$run_dir/auth.env"

perl -MPOSIX=setsid -e '
  setsid() or die $!; delete @ENV{qw(PHILO_ACTOR_TOKEN PHILO_DATABASE_URL)}; exec @ARGV or die $!;
' -- env PHILO_DATA_DIR="$data_dir" PHILO_HTTP_ADDR="127.0.0.1:8080" PHILO_AUTH_CREDENTIALS="$auth_creds" \
  go -C "$root/server" run ./cmd/philo-server &
server_pid=$!
auth_creds=""

deadline=$((SECONDS + 120))
until perl -MIO::Socket::INET -e '
  my $s = IO::Socket::INET->new(PeerAddr => "127.0.0.1", PeerPort => 8080, Timeout => 1) or exit 1;
  print $s "GET /v1/health HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n";
  my $l = <$s>; exit(defined($l) && $l =~ m{\AHTTP/1\.[01] 200\b} ? 0 : 1);
'; do
  kill -0 "$server_pid" 2>/dev/null || { printf '%s\n' "philo-server exited early." >&2; exit 1; }
  [[ "$SECONDS" -lt "$deadline" ]] || { printf '%s\n' "Timed out waiting for /v1/health." >&2; exit 1; }
  sleep 0.2
done

env -u PHILO_AUTH_CREDENTIALS -u PHILO_DATABASE_URL -u PHILO_DATA_DIR \
  PHILO_SERVER_URL="http://127.0.0.1:8080" PHILO_ACTOR_TOKEN="$auth_token" \
  nsh dev "$root/desktop" &
desktop_pid=$!
auth_token=""
wait "$desktop_pid"
