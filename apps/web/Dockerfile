# syntax=docker/dockerfile:1
# Web app: Vite build served by nginx, which also proxies /api/ to the API.
# Build context: repo root (the pnpm workspace and lockfile live there).
#   docker build -f apps/web/Dockerfile .
ARG NODE_VERSION=26.15
ARG NGINX_VERSION=1.30

FROM node:${NODE_VERSION}-alpine AS build
WORKDIR /src
# pnpm version pinned by packageManager in the root package.json.
RUN npm install -g pnpm@12.29.0
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY apps/web/package.json apps/web/
RUN --mount=type=cache,id=pnpm-store,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile --filter web
COPY apps/web apps/web
RUN pnpm --filter web build

FROM nginx:${NGINX_VERSION}-alpine
COPY apps/web/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /src/apps/web/dist /usr/share/nginx/html
EXPOSE 80
