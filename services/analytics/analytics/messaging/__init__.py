"""Mensageria do Analytics: envelope, inbox e consumidor do JetStream.

É o equivalente em Python de libs/go (envelope, inbox e natsx), com as mesmas
regras: validação contra os schemas de contracts/, efeito único por mensagem,
novas tentativas com espera crescente e fila de mensagens mortas.
"""
