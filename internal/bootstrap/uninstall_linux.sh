# Invoked through confirmed SSH and sudo, with a verified installation identity.
set -euo pipefail
export LC_ALL=C
home=$1
owner=$2
presence=$3
state="$home/.local/share/covey"
# covey-agent.service; installs from before the Covey rename used
# covey-agent.service.
units=(covey-agent.service covey-agent.service)
user_units="$home/.config/systemd/user"
sudoers=/etc/sudoers.d/covey-net
polkit=/etc/polkit-1/rules.d/49-covey-nm.rules

fail() { printf '%s\n' "$*" >&2; exit 1; }

port=8731
check_unit() {
    local file=$1 line prefix configured_port
    [[ ! -L "$file" ]] || fail "Refusing a linked unit at $file."
    [[ -e "$file" ]] || return 0
    [[ -f "$file" ]] || fail "Unexpected service file at $file."
    line=$(grep '^ExecStart=' "$file") || fail "Missing ExecStart in $file."
    [[ ( "$line" == "ExecStart=$state/bin/covey-core agent --state $state "* ||
         "$line" == "ExecStart=$state/bin/bridge-agent --state $state "* ) && "$line" != *$'\n'* ]] ||
        fail "The service at $file uses a different installation."
    configured_port=$(sed -nE 's/.* --port ([0-9]{1,5})( |$).*/\1/p' <<<"$line")
    if [[ -n "$configured_port" ]]; then port=$configured_port; fi
}

for unit in "${units[@]}"; do
    check_unit "$user_units/$unit"
    check_unit "/etc/systemd/system/$unit"
done
if [[ "$presence" == check-reinstall || "$presence" == prepare-reinstall ]]; then
    [[ -d "$state/bin" && "$(realpath -e -- "$state/bin")" == "$state/bin" && -f "$state/state.db" && ! -L "$state/state.db" ]] ||
        fail "No existing managed Covey installation was found for this SSH account."
    if [[ -e "$user_units" || -L "$user_units" ]]; then
        [[ -d "$user_units" && "$(realpath -e -- "$user_units")" == "$user_units" ]] ||
            fail "Invalid user service directory."
    fi
    if [[ "$presence" == prepare-reinstall ]]; then
        for unit in "${units[@]}"; do
            [[ ! -e "/etc/systemd/system/$unit" ]] || systemctl disable --now "$unit"
        done
    else
        systemctl --user show-environment >/dev/null || fail "The SSH account's systemd user manager is unavailable."
    fi
    printf '%s\n' "$port"
    exit 0
fi
for file in "$sudoers" "$polkit"; do
    [[ ! -L "$file" ]] || fail "Refusing a linked configuration at $file."
done
if [[ -e "$sudoers" ]]; then
    [[ -f "$sudoers" ]] && grep -Fq "$owner ALL=(root) NOPASSWD:" "$sudoers" &&
        grep -Fq 'reg set *,' "$sudoers" || fail "Unexpected Covey sudoers configuration."
fi
if [[ -e "$polkit" ]]; then
    [[ -f "$polkit" ]] && grep -Fq "subject.user == \"$owner\"" "$polkit" &&
        grep -Fq 'org.freedesktop.NetworkManager.' "$polkit" || fail "Unexpected Covey Polkit configuration."
fi
rules=''
if command -v ufw >/dev/null; then
    rules=$(ufw show added)
fi
rule="ufw allow $port/tcp comment 'Covey agent'"
lan_rule="^ufw allow in on ([[:alnum:]_.:-]+) from ([0-9a-fA-F:.]+/[0-9]{1,3}) to any port $port proto tcp comment 'Covey (agent|LAN)'$"
tailnet_rule="ufw allow in on tailscale0 to any port $port proto tcp comment 'Covey Tailscale'"
managed_rules=()
while IFS= read -r line; do
    if [[ "$line" == "$rule" || "$line" == "$tailnet_rule" || "$line" =~ $lan_rule ]]; then
        managed_rules+=("$line")
    fi
done <<<"$rules"
if [[ "$presence" == absent ]]; then
    for unit in "${units[@]}"; do
        [[ ! -e "/etc/systemd/system/$unit" && ! -e "$user_units/$unit" ]] ||
            fail "Installation identity is missing and managed files or rules remain."
    done
    [[ ! -e "$state" && ! -L "$state" && ! -e "$sudoers" && ! -e "$polkit" ]] &&
        [[ "${#managed_rules[@]}" -eq 0 ]] || fail "Installation identity is missing and managed files or rules remain."
    exit 0
fi

[[ ! -L "$state" && "$(realpath -e -- "$state")" == "$state" ]] ||
    fail "The installation directory changed."
uid=
user_systemctl() {
    runuser -u "$owner" -- env XDG_RUNTIME_DIR="/run/user/$uid" systemctl --user "$@"
}
for unit in "${units[@]}"; do
    if [[ -e "$user_units/$unit" ]]; then
        [[ "$(realpath -e -- "$user_units")" == "$user_units" ]] ||
            fail "The user service directory is redirected."
        uid=$(id -u "$owner")
        if [[ -S "/run/user/$uid/bus" ]]; then
            user_systemctl disable --now "$unit"
        else
            rm -f -- "$user_units/default.target.wants/$unit"
        fi
    fi
    if [[ -e "/etc/systemd/system/$unit" ]]; then
        systemctl disable --now "$unit"
    fi
done

# Only managed units are stopped. Refuse to remove a binary that is still running.
for exe in /proc/[0-9]*/exe; do
    target=$(readlink "$exe" 2>/dev/null) || continue
    for bin in covey-core bridge-agent; do
        [[ "$target" != "$state/bin/$bin" && "$target" != "$state/bin/$bin (deleted)" ]] ||
            fail "A Covey agent is still running outside the managed service."
    done
done

for line in "${managed_rules[@]}"; do
    if [[ "$line" == "$rule" ]]; then
        ufw --force delete allow "$port/tcp" comment 'Covey agent'
    elif [[ "$line" == "$tailnet_rule" ]]; then
        ufw --force delete allow in on tailscale0 to any port "$port" proto tcp
    elif [[ "$line" =~ $lan_rule ]]; then
        ufw --force delete allow in on "${BASH_REMATCH[1]}" from "${BASH_REMATCH[2]}" to any port "$port" proto tcp
    fi
done
# Rules the firewall helper adds for firewalld and iptables (best effort; ufw is handled above).
if command -v firewall-cmd >/dev/null && [[ "$(firewall-cmd --state 2>/dev/null)" == running ]]; then
    for zone in $(firewall-cmd --permanent --get-zones); do
        if firewall-cmd --permanent --zone="$zone" --query-port="$port/tcp" >/dev/null 2>&1; then
            firewall-cmd --permanent --zone="$zone" --remove-port="$port/tcp" >/dev/null 2>&1 || true
        fi
    done
    firewall-cmd --reload >/dev/null 2>&1 || true
fi
for ipt in iptables ip6tables; do
    command -v "$ipt" >/dev/null || continue
    while "$ipt" -C INPUT -p tcp --dport "$port" -m comment --comment 'Covey agent' -j ACCEPT 2>/dev/null; do
        "$ipt" -D INPUT -p tcp --dport "$port" -m comment --comment 'Covey agent' -j ACCEPT 2>/dev/null || break
    done
done
if command -v nmcli >/dev/null &&
   nmcli --get-values connection.id connection show id Covey-Direct 2>/dev/null | grep -Fxq Covey-Direct; then
    nmcli --wait 8 connection delete id Covey-Direct
fi
for unit in "${units[@]}"; do
    if [[ -e "/etc/systemd/system/$unit" ]]; then
        rm -f -- "/etc/systemd/system/$unit"
        rm -rf --one-file-system -- "/etc/systemd/system/$unit.d"
        systemctl daemon-reload
    fi
    if [[ -e "$user_units/$unit" ]]; then
        rm -f -- "$user_units/$unit"
        rm -rf --one-file-system -- "$user_units/$unit.d"
        if [[ -S "/run/user/$uid/bus" ]]; then user_systemctl daemon-reload; fi
    fi
done
rm -f -- "$sudoers" "$polkit"

# Anchor deletion to the verified parent. Do not follow symlinks or mount points.
cd -P -- "$home/.local/share"
[[ "$PWD" == "$home/.local/share" && ! -L covey ]] ||
    fail "The installation directory changed."
if command -v mountpoint >/dev/null && mountpoint -q -- covey; then
    fail "The installation directory is a mount point."
fi
rm -rf --one-file-system -- covey
