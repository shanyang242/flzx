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
FROM nginx:stable-alpine AS production-stage

RUN apk upgrade --no-cache

COPY --from=builder /app/nginx.production.conf /etc/nginx/nginx.conf

COPY --from=builder /app/dist /usr/share/nginx/html

EXPOSE 80

CMD ["nginx", "-g", "daemon off;"]
