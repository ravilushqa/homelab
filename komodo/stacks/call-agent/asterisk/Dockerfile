FROM ubuntu:26.04
RUN apt-get update \
  && apt-get install -y --no-install-recommends asterisk asterisk-modules ca-certificates gettext-base openssl \
  && rm -rf /var/lib/apt/lists/* /etc/asterisk/*
COPY etc/ /etc/asterisk-templates/
COPY entrypoint.sh /entrypoint.sh
ENTRYPOINT ["/entrypoint.sh"]
HEALTHCHECK --interval=30s --timeout=10s --retries=3 CMD asterisk -rx "core show uptime" || exit 1
