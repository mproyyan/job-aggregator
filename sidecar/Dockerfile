FROM node:22-bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    chromium \
    ca-certificates \
    fonts-liberation \
    libnss3 \
    libgbm1 \
    libasound2 \
    dumb-init \
  && rm -rf /var/lib/apt/lists/*

RUN npm install -g api-anything@0.7.0 && npm cache clean --force

ENV API_ANYTHING_BROWSER=/usr/bin/chromium \
    API_ANYTHING_HOME=/data/aa-home \
    API_ANYTHING_LOCAL_ONLY=1 \
    API_ANYTHING_PLAINTEXT=1

RUN mkdir -p /data/aa-home /data/specs

COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
