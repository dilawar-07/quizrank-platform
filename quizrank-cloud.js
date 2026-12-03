/* QuizRank's shared browser client. Session tokens stay in this tab's memory. */
const quizRankCloud = (() => {
  'use strict';
  const endpoint = 'https://vgdueglmjnipvuuosqlf.supabase.co';
  const publishableKey = 'sb_publishable_mHoNjKwJwnENshikwiwa9w_1-IMa1vv';
  const localOrigin = 'http://127.0.0.1:17384';
  const validOrigin = location.origin === localOrigin;
  const callbackPath = location.pathname === '/admin.html' ? '/admin.html' : location.pathname.replace(/index\.html$/, '');
  const pendingKey = 'quizrank.auth.pkce.' + callbackPath;
  const authRoot = '/auth/v1';
  const dataRoot = '/rest/v1/';
  let session = null;
  let refreshTask = null;
  let refreshTimer = null;
  let revision = 0;
  let recovering = false;
  const listeners = new Set();

  function changed() {
    for (const listener of listeners) listener(session?.user ?? null, recovering);
  }

  function clear() {
    revision += 1;
    session = null;
    recovering = false;
    clearTimeout(refreshTimer);
    changed();
  }

  async function request(path, {method = 'GET', body, token, prefer} = {}) {
    if (!validOrigin) throw new Error('Open QuizRank through its launcher to use cloud accounts.');
    let response;
    try {
      const headers = {apikey: publishableKey, 'Content-Type': 'application/json'};
      if (token) headers.Authorization = 'Bearer ' + token;
      if (prefer) headers.Prefer = prefer;
      response = await fetch(endpoint + path, {
        method, headers, body: body === undefined ? undefined : JSON.stringify(body),
        cache: 'no-store', credentials: 'omit', redirect: 'error',
        signal: AbortSignal.timeout(12000)
      });
    } catch {
      throw new Error('Could not reach QuizRank. Check your internet connection and retry.');
    }
    const result = await response.json().catch(() => null);
    if (!response.ok) {
      const error = new Error(result?.code === 'email_not_confirmed'
        ? 'Verify your email before signing in.'
        : response.status === 429 ? 'Too many requests. Wait a minute and try again.'
        : 'QuizRank could not complete that request.');
      error.status = response.status;
      error.code = result?.error_code ?? result?.code;
      const messages = {
        email_not_confirmed: 'Verify your email before signing in.',
        invalid_credentials: 'That email address or password is incorrect.',
        email_address_not_authorized: 'This project can only email its Supabase team inboxes. Use Google or GitHub for other accounts.',
        weak_password: 'Choose a stronger password and try again.',
        signup_disabled: 'Email registration is disabled. Try Google or GitHub.',
        otp_expired: 'This link has expired. Request a new one.'
      };
      if (Object.hasOwn(messages,error.code)) error.message = messages[error.code];
      throw error;
    }
    return result;
  }

  function save(response) {
    if (!response?.access_token || !response.refresh_token || !response.user?.id ||
        !response.user.email_confirmed_at || !Number.isFinite(response.expires_in)) {
      throw new Error('Verify your email before signing in.');
    }
    session = {
      access_token: response.access_token,
      refresh_token: response.refresh_token,
      user: response.user,
      expiresAt: Date.now() + response.expires_in * 1000
    };
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => refresh().catch(() => {}), Math.max(1000, response.expires_in * 1000 - 45000));
    changed();
    return session.user;
  }

  function refresh() {
    if (refreshTask) return refreshTask;
    if (!session) return Promise.reject(new Error('Sign in to continue.'));
    const previous = session;
    const expected = revision;
    refreshTask = request(authRoot + '/token?grant_type=refresh_token', {
      method: 'POST', body: {refresh_token: previous.refresh_token}
    }).then(next => {
      if (revision !== expected || session !== previous) throw new Error('Sign in to continue.');
      save(next);
      return session.access_token;
    }).catch(error => {
      if (revision === expected && session === previous) {
        if ([400, 401, 403, 422].includes(error.status) || Date.now() >= previous.expiresAt) clear();
        else refreshTimer = setTimeout(() => refresh().catch(() => {}), 15000);
      }
      throw error;
    }).finally(() => { refreshTask = null; });
    return refreshTask;
  }

  async function accessToken() {
    if (!session) throw new Error('Sign in to continue.');
    if (session.expiresAt <= Date.now() + 15000) return refresh();
    return session.access_token;
  }

  async function authorized(path, options) {
    const expected = revision;
    try {
      const result = await request(path, {...options, token: await accessToken()});
      if (revision !== expected) throw new Error('Sign in to continue.');
      return result;
    } catch (error) {
      if (error.status === 401 && revision === expected) clear();
      throw error;
    }
  }

  async function login(email, password) {
    clear();
    const expected = revision;
    const result = await request(authRoot + '/token?grant_type=password',
      {method: 'POST', body: {email, password}});
    if (expected !== revision) throw new Error('Sign in to continue.');
    return save(result);
  }

  const base64url = bytes => btoa(String.fromCharCode(...bytes)).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '');
  async function prepareChallenge(kind) {
    if (!validOrigin || !crypto.subtle) throw new Error('Open QuizRank through its launcher to use email links.');
    const verifier = base64url(crypto.getRandomValues(new Uint8Array(48)));
    const challenge = base64url(new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier))));
    sessionStorage.setItem(pendingKey, JSON.stringify({kind, verifier, deadline: Date.now() + 3600000}));
    const callback = new URL(callbackPath, location.origin);
    callback.searchParams.set('qr_auth', kind);
    return {callback, challenge};
  }

  async function loginWithProvider(provider) {
    if (!['google','github'].includes(provider)) throw new Error('Choose Google or GitHub.');
    const settings = await request(authRoot + '/settings');
    if (settings?.external?.[provider] !== true) {
      throw new Error((provider === 'google' ? 'Google' : 'GitHub') + ' sign-in is awaiting project setup. Email sign-in is available.');
    }
    const {callback, challenge} = await prepareChallenge('oauth');
    const params = new URLSearchParams({
      provider, redirect_to: callback.toString(), code_challenge: challenge, code_challenge_method: 's256'
    });
    location.assign(endpoint + authRoot + '/authorize?' + params);
  }

  async function emailAction(kind, email, password, name) {
    const {callback, challenge} = await prepareChallenge(kind);
    const route = kind === 'signup' ? '/signup' : '/recover';
    const body = {email, code_challenge: challenge, code_challenge_method: 's256'};
    if (kind === 'signup') Object.assign(body, {password, data: {display_name: name}});
    const response = await request(authRoot + route + '?redirect_to=' + encodeURIComponent(callback), {method: 'POST', body});
    if (response?.access_token) {
      await request(authRoot + '/logout?scope=local', {method: 'POST', token: response.access_token});
      throw new Error('Email confirmation must be enabled for QuizRank registration.');
    }
  }

  async function completeEmail() {
    const url = new URL(location.href);
    const kind = url.searchParams.get('qr_auth');
    const code = url.searchParams.get('code');
    const authError = url.searchParams.has('error') || /(?:^#|&)error=/.test(url.hash);
    if (!kind && !code && !authError && !url.hash.startsWith('#access_token=')) return null;
    for (const param of ['qr_auth','code','error','error_code','error_description']) url.searchParams.delete(param);
    url.hash = '';
    history.replaceState(null, '', url.pathname + url.search);
    if (authError || !code || !['signup','recovery','oauth'].includes(kind)) {
      throw new Error('This email link is invalid or expired. Request a new link.');
    }
    const pending = JSON.parse(sessionStorage.getItem(pendingKey) || 'null');
    if (!pending || pending.kind !== kind || pending.deadline <= Date.now()) {
      throw new Error('Paste the email link into the QuizRank tab that requested it, or request a new one.');
    }
    sessionStorage.removeItem(pendingKey);
    clear();
    const expected = revision;
    const result = await request(authRoot + '/token?grant_type=pkce', {
      method: 'POST', body: {auth_code: code, code_verifier: pending.verifier}
    });
    if (revision !== expected) throw new Error('Request a new email link.');
    if (kind === 'signup') {
      await request(authRoot + '/logout?scope=local', {method: 'POST', token: result.access_token});
      return kind;
    }
    recovering = kind === 'recovery';
    save(result);
    return kind;
  }

  async function logout() {
    const previous = session;
    clear();
    sessionStorage.removeItem(pendingKey);
    if (!previous) return;
    await request(authRoot + '/logout?scope=local', {method: 'POST', token: previous.access_token});
  }

  return Object.freeze({
    login, loginWithProvider, logout, completeEmail, accessToken,
    register: (email, password, name) => emailAction('signup', email, password, name),
    recover: email => emailAction('recovery', email),
    async reset(password) {
      if (!recovering) throw new Error('Open the password reset link first.');
      await authorized(authRoot + '/user', {method: 'PUT', body: {password}});
      const current = session;
      clear();
      await request(authRoot + '/logout?scope=global', {method: 'POST', token: current.access_token});
    },
    user: () => recovering ? null : session?.user ?? null,
    onChange: listener => listeners.add(listener),
    ready: () => validOrigin,
    get: resource => authorized(dataRoot + resource),
    change: (resource, method, body, prefer = 'return=representation') => authorized(dataRoot + resource, {method, body, prefer}),
    rpc: (name, body = {}) => authorized(dataRoot + 'rpc/' + name, {method: 'POST', body})
  });
})();
