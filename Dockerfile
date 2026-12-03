FROM ubuntu:24.04

RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends \
    ca-certificates zlib1g libstdc++6 \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /data /app/seed-data

COPY chatbridge /usr/local/bin/chatbridge
COPY forwards.json /app/forwards.json
COPY data/ /app/seed-data/

WORKDIR /app
ENV DATA_DIR=/data
ENV SEED_DATA_DIR=/app/seed-data
ENV FORWARDS_FILE=/app/forwards.json
ENV PORT=5000
EXPOSE 5000
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/chatbridge"]
