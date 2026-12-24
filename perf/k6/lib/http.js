import http from 'k6/http';
import { check } from 'k6';
import { BASE_URL } from './config.js';

export function headers(token) {
  const h = { 'Content-Type': 'application/json' };
  if (token) h.Authorization = 'Bearer ' + token;
  return h;
}

export function req(method, path, opts) {
  opts = opts || {};
  const params = {
    headers: headers(opts.token),
    tags: { area: opts.area || 'misc', op: opts.op || 'misc' },
  };
  if (opts.timeout) params.timeout = opts.timeout;
  let body = null;
  if (opts.body !== undefined && opts.body !== null) body = JSON.stringify(opts.body);
  return http.request(method, BASE_URL + path, body, params);
}

export function get(path, token, area, op, timeout) {
  return req('GET', path, { token: token, area: area, op: op, timeout: timeout });
}

export function post(path, body, token, area, op) {
  return req('POST', path, { token: token, body: body, area: area, op: op });
}

function bodySuccess(res) {
  try {
    const b = res.json();
    return !!(b && b.success === true);
  } catch (e) {
    return false;
  }
}

// ok checks expected status plus success:true for JSON responses. 2xx empty
// responses (204) only need the status check.
export function ok(res, label, expected) {
  expected = expected || [200];
  const statusOk = expected.indexOf(res.status) !== -1;
  if (expected.every(function (s) { return s === 204 || s === 202; })) {
    return check(res, { [label + ' status ' + expected.join('/')]: function () { return statusOk; } });
  }
  if (res.status === 204) {
    return check(res, { [label + ' status ' + expected.join('/')]: function () { return statusOk; } });
  }
  return check(res, {
    [label + ' status ' + expected.join('/')]: function () { return statusOk; },
    [label + ' success']: function () { return statusOk && bodySuccess(res); },
  });
}

export function dataOf(res) {
  try {
    return res.json('data');
  } catch (e) {
    return null;
  }
}

export function firstId(res, label) {
  const data = dataOf(res);
  if (Array.isArray(data) && data.length > 0 && data[0] && data[0].id) return data[0].id;
  if (data && data.id) return data.id;
  throw new Error(label + ': missing id in response');
}

// batch runs requests concurrently and checks every response (default 200).
// items: [{ method, path, token, body, area, op, expect, timeout }]
export function batch(items) {
  const requests = items.map(function (it) {
    const params = {
      headers: headers(it.token),
      tags: { area: it.area || 'misc', op: it.op || 'misc' },
    };
    if (it.timeout) params.timeout = it.timeout;
    let body = null;
    if (it.body !== undefined && it.body !== null) body = JSON.stringify(it.body);
    return {
      method: it.method || 'GET',
      url: BASE_URL + it.path,
      body: body,
      params: params,
    };
  });
  const responses = http.batch(requests);
  for (let i = 0; i < responses.length; i++) {
    ok(responses[i], items[i].op || ('batch_' + i), items[i].expect || [200]);
  }
  return responses;
}
