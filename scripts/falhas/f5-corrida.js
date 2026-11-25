// F5 · Corrida pelo recurso (script do k6, chamado por f5-corrida.sh).
//
// 100 usuários virtuais fazem, ao mesmo tempo, uma ordem de compra de R$ 100
// cada, numa conta com R$ 1.000. O teste só passa com exatamente 10 respostas
// 202 e 90 respostas 409: uma ordem aceita a mais seria saldo vendido duas vezes.

import http from 'k6/http';
import { Counter } from 'k6/metrics';

const accepted = new Counter('orders_accepted_202');
const rejected = new Counter('orders_rejected_409');
const other = new Counter('orders_other_status');

export const options = {
  scenarios: {
    burst: { executor: 'per-vu-iterations', vus: 100, iterations: 1, maxDuration: '60s' },
  },
  thresholds: {
    orders_accepted_202: ['count==10'],
    orders_rejected_409: ['count==90'],
    orders_other_status: ['count==0'],
  },
};

export default function () {
  const body = JSON.stringify({
    accountId: __ENV.ACCOUNT_ID,
    symbol: 'BTC',
    side: 'buy',
    amount: '100.00',
  });
  const res = http.post(`${__ENV.CORE_URL}/api/orders`, body, {
    headers: { 'Content-Type': 'application/json' },
  });

  // Todo contador recebe um valor em toda resposta: um contador sem amostras
  // não teria o que comparar no limite.
  accepted.add(res.status === 202 ? 1 : 0);
  rejected.add(res.status === 409 ? 1 : 0);
  other.add(res.status !== 202 && res.status !== 409 ? 1 : 0);
}
