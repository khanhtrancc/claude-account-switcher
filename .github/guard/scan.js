'use strict';

// scan tells whether text posted here by someone else tries to get readers to
// run or download code, like the comment on #104 that said to paste
// iex (irm ("sy{0}core.sb{1}" -f "s","s")) into PowerShell. guard.js acts on
// the answer, scan.test.js holds the cases.
//
// It returns null, or { action, reason }. "delete" is for a command that
// fetches code from the internet and runs it at once: no bug report or answer
// here needs one. "hide" is for a link to an archive, an installer or a file
// hoster: probably spam, but a person could have a reason, so the comment is
// only folded away as spam and can be shown again.

// A command that downloads and runs code.
const runPatterns = [
  ['PowerShell download and run', /\b(iex|invoke-expression)\b[\s\S]{0,200}?\b(irm|iwr|curl|wget|invoke-restmethod|invoke-webrequest|downloadstring|downloadfile|net\.webclient)\b/i],
  ['PowerShell download and run', /\b(irm|iwr|invoke-restmethod|invoke-webrequest|downloadstring)\b[^\n]{0,200}\|\s*&?\s*\(?\s*(iex|invoke-expression)\b/i],
  ['encoded PowerShell', /\b(powershell|pwsh)(\.exe)?\b[^\n]{0,80}\s[-/](e|ec|en|enc|encodedcommand)\s+[A-Za-z0-9+/=]{20,}/i],
  ['shell download and run', /\b(curl|wget)\b[^\n]{0,200}\|\s*(sudo\s+)?(sh|bash|zsh|dash|python3?|perl)\b/i],
  ['shell download and run', /\b(sh|bash|zsh)\s+(-c\s+)?["']?(<\(|\$\()\s*(curl|wget)\b/i],
  ['base64 into a shell', /\bbase64\s+(-d|-D|--decode)\b[^\n]{0,80}\|\s*(sudo\s+)?(sh|bash|zsh)\b/i],
  ['Windows download tool', /\b(mshta|regsvr32|rundll32|bitsadmin)(\.exe)?\b[^\n]{0,120}(https?:\/\/|\\\\)/i],
  ['Windows download tool', /\bcertutil(\.exe)?\b[^\n]{0,80}[-/]urlcache\b/i],
];

// Places that host files for anyone. A bug report has no use for them.
const hosters = /\b(mediafire\.com|mega\.nz|gofile\.io|pixeldrain\.com|anonfiles\.\w+|transfer\.sh|catbox\.moe|sendspace\.com|wetransfer\.com|we\.tl|1drv\.ms|dropbox\.com|drive\.google\.com)\b/i;

// A link to an archive or a program. Release files of this repository are fine.
const fileLink = /https?:\/\/[^\s)>\]"'`]+?\.(zip|rar|7z|exe|msi|msix|scr|bat|cmd|ps1|vbs|jar|dmg|pkg|apk|appimage)(?=[\s)>\]"'`?#]|$)/gi;
const ownRelease = /^https:\/\/github\.com\/SnlperStripes\/claude-account-switcher\/releases\//i;

function scan(text) {
  // Zero width characters can hide a match without changing what is shown.
  const t = String(text || '').replace(/[​-‍⁠﻿]/g, '');
  for (const [reason, re] of runPatterns) {
    if (re.test(t)) return { action: 'delete', reason };
  }
  if (hosters.test(t)) return { action: 'hide', reason: 'link to a file hoster' };
  for (const m of t.matchAll(fileLink)) {
    if (!ownRelease.test(m[0])) return { action: 'hide', reason: 'link to an archive or program' };
  }
  return null;
}

module.exports = { scan };
