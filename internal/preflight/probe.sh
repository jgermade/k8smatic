# k8smatic preflight probe. Read-only: it inspects the host and changes nothing.
# Output: one "key=value" line per fact. Must stay POSIX sh.
set +e

uid=$(id -u)
echo "uid=$uid"
if [ "$uid" = 0 ]; then
  SUDO=""; echo "sudo=root"
elif sudo -n true 2>/dev/null; then
  SUDO="sudo -n"; echo "sudo=yes"
else
  SUDO=""; echo "sudo=no"
fi

if [ -r /etc/os-release ]; then
  . /etc/os-release
  echo "os_id=$ID"
  echo "os_version=$VERSION_ID"
  echo "os_name=$PRETTY_NAME"
fi
echo "arch=$(uname -m)"

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  echo "init=systemd"
elif command -v rc-service >/dev/null 2>&1; then
  echo "init=openrc"
else
  echo "init=unknown"
fi

echo "cgroup_fs=$(stat -fc %T /sys/fs/cgroup 2>/dev/null)"
echo "mem_kib=$(awk '/^MemTotal:/{print $2}' /proc/meminfo 2>/dev/null)"
echo "cpus=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null)"
echo "disk_avail_kib=$(df -Pk /var/lib 2>/dev/null | awk 'NR==2{print $4}')"

if command -v ss >/dev/null 2>&1; then
  echo "tcp_listen=$(ss -Htln 2>/dev/null | awk '{print $4}' | sed 's/.*://' | sort -un | tr '\n' ' ')"
  echo "udp_listen=$(ss -Huln 2>/dev/null | awk '{print $4}' | sed 's/.*://' | sort -un | tr '\n' ' ')"
else
  echo "ss=missing"
fi

if command -v ufw >/dev/null 2>&1; then
  echo "ufw=$($SUDO ufw status 2>/dev/null | awk 'NR==1{print $2}')"
fi
if command -v firewall-cmd >/dev/null 2>&1; then
  echo "firewalld=$($SUDO firewall-cmd --state 2>/dev/null)"
fi

if command -v ip >/dev/null 2>&1; then
  iface=$(ip -o route get 1.1.1.1 2>/dev/null | sed -n 's/.* dev \([^ ]*\).*/\1/p')
  echo "iface=$iface"
  if [ -n "$iface" ]; then
    echo "mtu=$(cat "/sys/class/net/$iface/mtu" 2>/dev/null)"
  fi
else
  echo "ip=missing"
fi

echo "nameservers=$(awk '/^nameserver/{print $2}' /etc/resolv.conf 2>/dev/null | tr '\n' ' ')"
if getent hosts get.k3s.io >/dev/null 2>&1; then echo "resolve=ok"; else echo "resolve=fail"; fi

if command -v curl >/dev/null 2>&1; then
  echo "downloader=curl"
  if curl -fsS -o /dev/null --max-time 10 https://get.k3s.io 2>/dev/null; then echo "reach=ok"; else echo "reach=fail"; fi
elif command -v wget >/dev/null 2>&1; then
  echo "downloader=wget"
  if wget -q -O /dev/null -T 10 https://get.k3s.io 2>/dev/null; then echo "reach=ok"; else echo "reach=fail"; fi
else
  echo "downloader=none"
fi

if command -v k3s >/dev/null 2>&1; then
  echo "k3s_version=$(k3s --version 2>/dev/null | awk 'NR==1{print $3}')"
elif [ -x /usr/local/bin/k3s ]; then
  echo "k3s_version=$(/usr/local/bin/k3s --version 2>/dev/null | awk 'NR==1{print $3}')"
fi
if command -v systemctl >/dev/null 2>&1; then
  echo "k3s_active=$(systemctl is-active k3s 2>/dev/null)"
fi

if command -v getenforce >/dev/null 2>&1; then
  echo "selinux=$(getenforce 2>/dev/null)"
fi

if command -v timedatectl >/dev/null 2>&1; then
  echo "ntp_sync=$(timedatectl show -p NTPSynchronized --value 2>/dev/null)"
fi
