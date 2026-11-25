# syntax=docker/dockerfile:1
# Contexto de build: raiz do repositório (docker compose cuida disso).

FROM python:3.14-slim
ENV PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1 \
    PORT=8080
WORKDIR /app
RUN useradd --create-home --uid 10001 app
COPY services/analytics/requirements.txt .
RUN pip install -r requirements.txt
COPY contracts/ contracts/
COPY services/analytics/analytics/ analytics/
# A imagem oficial vem sem o bytecode da biblioteca padrão. Compilar aqui evita
# que cada processo recompile os imports: o healthcheck roda a cada 10 s, e a
# leitura do segredo é um subprocesso.
RUN python -m compileall -q /usr/local/lib/python3.14 /app/analytics
USER app
EXPOSE 8080
CMD ["python", "-m", "analytics"]
