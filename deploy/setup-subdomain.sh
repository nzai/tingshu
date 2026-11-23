#!/usr/bin/env bash
# 给 tingshu.smallbaby.vip 申请证书并接上 nginx。需要 root：sudo bash deploy/setup-subdomain.sh
#
# 为什么不能由 agent 代跑：本机沙箱设了 no_new_privs，sudo 无法提权；
# 同时 /etc/letsencrypt 与 /etc/nginx 都是 root-only，agent 连读都读不到。
#
# 这个脚本可以重复跑：证书已存在就跳过签发，配置已存在就覆盖前先备份。
set -euo pipefail

DOMAIN="${DOMAIN:-tingshu.smallbaby.vip}"
WEBROOT=/var/www/acme
CONF=/etc/nginx/conf.d/${DOMAIN}.conf
BACKEND="${BACKEND:-127.0.0.1:3999}"
CERT_DIR=/etc/letsencrypt/live/${DOMAIN}

if [ "$(id -u)" -ne 0 ]; then
  echo "需要 root：sudo bash $0" >&2
  exit 1
fi

echo "== 1. 准备 ACME webroot =="
mkdir -p "$WEBROOT/.well-known/acme-challenge"
chmod -R 755 /var/www/acme

echo "== 2. 先放一个只用于验证的 80 端口 server 块 =="
if [ -f "$CONF" ]; then
  cp "$CONF" "${CONF}.bak-$(date +%Y%m%d-%H%M%S)"
fi
cat > "$CONF" <<NGINX
server {
    server_name ${DOMAIN};
    listen 80;

    location /.well-known/acme-challenge/ {
        root ${WEBROOT};
        default_type "text/plain";
    }

    location / {
        return 404;
    }
}
NGINX

nginx -t
systemctl reload nginx

echo "== 3. 签发证书（webroot，不影响已跑着的站点） =="
if [ -f "${CERT_DIR}/fullchain.pem" ]; then
  echo "证书已存在，跳过签发"
else
  certbot certonly --webroot -w "$WEBROOT" -d "$DOMAIN" --non-interactive --agree-tos \
    --keep-until-expiring -m "$(git config user.email 2>/dev/null || echo admin@${DOMAIN})" \
    || { echo "签发失败：确认 ${DOMAIN} 已解析到本机、80 端口对本机可达" >&2; exit 1; }
fi

echo "== 4. 替换成正式配置（80 跳 443，443 反代后端） =="
cat > "$CONF" <<NGINX
server {
    server_name ${DOMAIN};

    client_max_body_size 300m;      # 上传 PDF 用

    location / {
        proxy_pass http://${BACKEND};
        proxy_http_version 1.1;

        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";

        proxy_buffering off;        # SSE 进度要实时
        proxy_cache off;
        proxy_read_timeout 3600s;   # 生成任务长连接
    }

    listen 443 ssl;
    ssl_certificate     ${CERT_DIR}/fullchain.pem;
    ssl_certificate_key ${CERT_DIR}/privkey.pem;
    include /etc/letsencrypt/options-ssl-nginx.conf;
    ssl_dhparam /etc/letsencrypt/ssl-dhparams.pem;
}

server {
    if (\$host = ${DOMAIN}) {
        return 301 https://\$host\$request_uri;
    }

    server_name ${DOMAIN};
    listen 80;
    return 404;
}
NGINX

nginx -t
systemctl reload nginx

echo "== 完成 =="
echo "https://${DOMAIN}/  →  http://${BACKEND}"
echo "证书续期由 certbot.timer 负责：systemctl list-timers | grep certbot"
