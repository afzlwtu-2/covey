#!/bin/bash
# Covey firewall helper. Runs as root: firewall_linux.sh open|close PORT
# Opens (or closes) the Covey agent port for every source address and interface, because a
# phone changes its address and network all the time and every connection is mutually
# authenticated anyway. Prints one "tool: result" line per firewall it handled.
set -u
export LC_ALL=C
action=${1:-open}
port=${2:-8731}
tag='Covey agent'
handled=0

if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q 'Status: active'; then
    handled=1
    if [ "$action" = open ]; then
        if ufw allow "$port/tcp" comment "$tag" >/dev/null 2>&1; then echo "ufw: opened $port/tcp"; else echo "ufw: failed"; fi
    else
        ufw --force delete allow "$port/tcp" comment "$tag" >/dev/null 2>&1 && echo "ufw: closed $port/tcp" || echo "ufw: nothing to close"
    fi
fi

if command -v firewall-cmd >/dev/null 2>&1 && [ "$(firewall-cmd --state 2>/dev/null)" = running ]; then
    handled=1
    zones=$( { firewall-cmd --get-default-zone; firewall-cmd --get-active-zones | grep -v '^[[:space:]]'; } 2>/dev/null | sort -u)
    changed=0
    for zone in $zones; do
        if [ "$action" = open ]; then
            firewall-cmd --permanent --zone="$zone" --add-port="$port/tcp" >/dev/null 2>&1 && changed=1
        else
            firewall-cmd --permanent --zone="$zone" --remove-port="$port/tcp" >/dev/null 2>&1 && changed=1
        fi
    done
    if [ "$changed" = 1 ] && firewall-cmd --reload >/dev/null 2>&1; then
        echo "firewalld: $action $port/tcp in zones: $(echo $zones)"
    else
        echo "firewalld: failed"
    fi
fi

# iptables is only touched when neither ufw nor firewalld manages it and INPUT can refuse traffic.
if [ "$handled" = 0 ]; then
    for ipt in iptables ip6tables; do
        command -v "$ipt" >/dev/null 2>&1 || continue
        "$ipt" -S INPUT >/dev/null 2>&1 || continue
        if ! "$ipt" -S INPUT | grep -Eq '^-P INPUT (DROP|REJECT)|-j (DROP|REJECT)'; then continue; fi
        handled=1
        rule=(INPUT -p tcp --dport "$port" -m comment --comment "$tag" -j ACCEPT)
        if [ "$action" = open ]; then
            "$ipt" -C "${rule[@]}" 2>/dev/null || "$ipt" -I "${rule[@]:0:1}" 1 "${rule[@]:1}" 2>/dev/null
        else
            while "$ipt" -C "${rule[@]}" 2>/dev/null; do "$ipt" -D "${rule[@]}" 2>/dev/null || break; done
        fi
        saved=''
        if command -v netfilter-persistent >/dev/null 2>&1; then netfilter-persistent save >/dev/null 2>&1 && saved=' (saved)'; fi
        [ -n "$saved" ] || saved=' (not saved: lasts until reboot unless your distribution saves rules)'
        echo "$ipt: $action $port/tcp$saved"
    done
    # nftables without the iptables front end.
    if [ "$handled" = 0 ] && command -v nft >/dev/null 2>&1; then
        chains=$(nft -a list ruleset 2>/dev/null | awk '
            /^table / { fam=$2; tab=$3 }
            /^[[:space:]]*chain / { chain=$2 }
            /hook input/ && /policy (drop|reject)/ { print fam, tab, chain }' | sort -u)
        while read -r fam tab chain; do
            [ -n "$chain" ] || continue
            handled=1
            if [ "$action" = open ]; then
                nft list chain "$fam" "$tab" "$chain" 2>/dev/null | grep -q "$tag" ||
                    nft insert rule "$fam" "$tab" "$chain" tcp dport "$port" accept comment "\"$tag\"" 2>/dev/null
            else
                for h in $(nft -a list chain "$fam" "$tab" "$chain" 2>/dev/null | awk -v t="$tag" '$0 ~ t { print $NF }'); do
                    nft delete rule "$fam" "$tab" "$chain" handle "$h" 2>/dev/null
                done
            fi
            echo "nftables: $action $port/tcp in $fam $tab $chain (lasts until reboot unless your distribution saves rules)"
        done <<<"$chains"
    fi
fi

[ "$handled" = 1 ] || echo "none: no active firewall blocks incoming connections"
