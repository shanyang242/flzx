# 多阶段构建 - 构建阶段
FROM --platform=$BUILDPLATFORM node:22-alpine AS builder

WORKDIR /app

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN corepack enable pnpm && pnpm install --frozen-lockfile

COPY . .
ARG VITE_API_BASE
ARG FLZX_TRUSTED_PANEL_ORIGINS
RUN node scripts/nginx-csp.mjs nginx.production.conf && pnpm run build

# 生产阶段
FROM alpine:3.25 AS production-stage

RUN apk upgrade --no-cache \
  && apk add --no-cache nginx ca-certificates \
  && mkdir -p /run/nginx /var/log/nginx \
  && ln -sf /dev/stdout /var/log/nginx/access.log \
  && ln -sf /dev/stderr /var/log/nginx/error.log

COPY --from=builder /app/nginx.production.conf /etc/nginx/nginx.conf

COPY --from=builder /app/dist /usr/share/nginx/html

EXPOSE 80

STOPSIGNAL SIGQUIT
CMD ["nginx", "-g", "daemon off;"]
