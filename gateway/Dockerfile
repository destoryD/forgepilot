FROM python:3.12-slim AS dependencies
WORKDIR /opt/gateway
COPY requirements.txt .
RUN python -m venv /opt/venv \
 && /opt/venv/bin/python -m pip install --no-cache-dir --only-binary=:all: -r requirements.txt \
 && /opt/venv/bin/python -m pip check

FROM python:3.12-slim
COPY --from=dependencies /opt/venv /opt/venv
WORKDIR /opt/gateway
COPY providers.py server.py ./
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 HOME=/tmp
USER 10001:10001
EXPOSE 9090
CMD ["/opt/venv/bin/python", "server.py"]
