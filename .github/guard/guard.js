'use strict';

// Run by .github/workflows/guard.yml on new and edited issues, comments and
// discussions. The text comes from anyone, and this job holds a token that can
// write, so the text is only matched, never run or put into a command.
//
// What scan.js marks "delete" is removed: a comment is deleted, an issue or
// discussion gets its text replaced, is closed and locked. What it marks
// "hide" is folded away as spam, for comments only. Text from the owner,
// members and collaborators is left alone.

const fs = require('fs');
const { scan } = require('./scan.js');

const trusted = new Set(['OWNER', 'MEMBER', 'COLLABORATOR']);
const removed = 'Removed automatically: this asked readers to run a command that downloads and runs code, or to download a file. ' +
  'Never run commands from issues or comments. The switcher never needs anything pasted into PowerShell or a terminal, and fixes come as releases of this repository.';

async function api(method, path, body) {
  const res = await fetch(`https://api.github.com${path}`, {
    method,
    headers: {
      authorization: `Bearer ${process.env.GITHUB_TOKEN}`,
      accept: 'application/vnd.github+json',
      'x-github-api-version': '2022-11-28',
      'user-agent': 'claude-account-switcher-guard',
    },
    body: body && JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
  return res.status === 204 ? null : res.json();
}

async function graphql(query, variables) {
  const out = await api('POST', '/graphql', { query, variables });
  if (out.errors) throw new Error(JSON.stringify(out.errors));
  return out.data;
}

const minimize = 'mutation($id: ID!) { minimizeComment(input: {subjectId: $id, classifier: SPAM}) { clientMutationId } }';

// target picks what the event is about: the comment if there is one, else
// the issue or discussion itself.
function target(name, e) {
  if (e.comment) return { kind: name === 'discussion_comment' ? 'discussion comment' : 'comment', item: e.comment, text: e.comment.body };
  if (e.issue) return { kind: 'issue', item: e.issue, text: `${e.issue.title}\n${e.issue.body || ''}` };
  if (e.discussion) return { kind: 'discussion', item: e.discussion, text: `${e.discussion.title}\n${e.discussion.body || ''}` };
  return null;
}

async function act(t, verdict) {
  const repo = process.env.GITHUB_REPOSITORY;
  const { item } = t;
  if (t.kind === 'comment') {
    if (verdict.action === 'delete') return api('DELETE', `/repos/${repo}/issues/comments/${item.id}`);
    return graphql(minimize, { id: item.node_id });
  }
  if (t.kind === 'discussion comment') {
    if (verdict.action === 'delete') return graphql('mutation($id: ID!) { deleteDiscussionComment(input: {id: $id}) { clientMutationId } }', { id: item.node_id });
    return graphql(minimize, { id: item.node_id });
  }
  // An issue or discussion cannot be deleted with this token, and a link
  // alone is not reason enough to take down someone's report.
  if (verdict.action !== 'delete') return null;
  if (t.kind === 'issue') {
    await api('PATCH', `/repos/${repo}/issues/${item.number}`, { title: 'Removed', body: removed, state: 'closed', state_reason: 'not_planned' });
    return api('PUT', `/repos/${repo}/issues/${item.number}/lock`, { lock_reason: 'spam' });
  }
  await graphql('mutation($id: ID!, $body: String!) { updateDiscussion(input: {discussionId: $id, title: "Removed", body: $body}) { clientMutationId } }', { id: item.node_id, body: removed });
  return graphql('mutation($id: ID!) { lockLockable(input: {lockableId: $id, lockReason: SPAM}) { clientMutationId } }', { id: item.node_id });
}

async function main() {
  const event = JSON.parse(fs.readFileSync(process.env.GITHUB_EVENT_PATH, 'utf8'));
  const t = target(process.env.GITHUB_EVENT_NAME, event);
  if (!t || trusted.has(t.item.author_association)) return;
  const verdict = scan(t.text);
  if (!verdict) return;
  // The log is public, so it names the author and the reason but never
  // repeats the text.
  const line = `${verdict.action}: ${t.kind} by ${t.item.user.login} (${t.item.html_url}), ${verdict.reason}`;
  console.log(line);
  await act(t, verdict);
  if (process.env.GITHUB_STEP_SUMMARY) fs.appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${line}\n`);
}

if (require.main === module) {
  main().catch((err) => {
    console.error(err.message);
    process.exitCode = 1;
  });
}

module.exports = { target };
