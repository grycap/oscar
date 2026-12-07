FROM python:3.12-slim-bookworm
RUN pip install --no-cache-dir --only-binary=:all: firecrawl-anydoc==0.2.4
WORKDIR /app
COPY server.py .
USER 65534:65534
CMD ["python", "server.py"]
