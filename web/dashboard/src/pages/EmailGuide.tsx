import { useState, useEffect } from 'react';
import { Link as RouterLink } from 'react-router';
import { Mail, Copy, Check, ExternalLink } from 'lucide-react';
import { fetchDomains, fetchServerIPs, type DomainData } from '@/lib/api';
import { copyText } from '@/lib/clipboard';

export default function EmailGuide() {
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [selectedDomain, setSelectedDomain] = useState('');
  const [serverIP, setServerIP] = useState('');
  const [copied, setCopied] = useState('');
  // Clipboard failures must be visible: the operator copies DNS records from
  // this guide into their provider — a check icon on a failed copy sends
  // them away with records that were never copied.
  const [copyError, setCopyError] = useState('');
  // a failed domain list must not read as "No domains yet"
  const [loadError, setLoadError] = useState('');

  useEffect(() => {
    fetchDomains().then(d => { const list = d ?? []; setDomains(list); if (list.length > 0) setSelectedDomain(list[0].host); setLoadError(''); }).catch((e: Error) => setLoadError(e.message));
    fetchServerIPs().then(data => setServerIP(data?.public_ip || '')).catch(() => {});
  }, []);

  const copy = async (text: string, label: string) => {
    if (!(await copyText(text))) {
      setCopyError('Copy failed — select the value and copy it manually.');
      return;
    }
    setCopyError('');
    setCopied(label);
    setTimeout(() => setCopied(''), 2000);
  };

  // The previous heuristic — split('.').slice(-2).join('.') — got country-
  // code TLDs spectacularly wrong: example.co.uk → "co.uk", example.com.tr
  // → "com.tr". The user would copy those into DNS and end up configuring
  // records on a TLD they don't own. Without bundling the Public Suffix
  // List, the safe move is to use whatever domain the user picked from
  // the selector — they can choose the apex themselves.
  const domain = selectedDomain;
  const baseDomain = domain;

  const records = [
    {
      type: 'MX',
      name: baseDomain,
      value: `10 mail.${baseDomain}`,
      description: 'Points email to your mail server',
      priority: 'Required',
    },
    {
      type: 'A',
      name: `mail.${baseDomain}`,
      value: serverIP || 'YOUR_SERVER_IP',
      description: 'Mail server hostname resolves to your server',
      priority: 'Required',
    },
    {
      type: 'TXT (SPF)',
      name: baseDomain,
      value: `v=spf1 ip4:${serverIP || 'YOUR_SERVER_IP'} -all`,
      description: 'Authorizes your server to send email for this domain',
      priority: 'Required',
    },
    {
      type: 'TXT (DMARC)',
      name: `_dmarc.${baseDomain}`,
      value: `v=DMARC1; p=quarantine; rua=mailto:admin@${baseDomain}`,
      description: 'Tells receivers what to do with unauthenticated email',
      priority: 'Recommended',
    },
    {
      type: 'TXT (DKIM)',
      name: `default._domainkey.${baseDomain}`,
      value: 'v=DKIM1; k=rsa; p=YOUR_PUBLIC_KEY',
      description: 'Cryptographic signature for outgoing emails (generate key with your mail server)',
      priority: 'Recommended',
    },
    {
      type: 'PTR (rDNS)',
      name: serverIP || 'YOUR_SERVER_IP',
      value: `mail.${baseDomain}`,
      description: 'Reverse DNS, set in your hosting provider\'s control panel',
      priority: 'Required',
    },
  ];

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight text-foreground">Email Configuration</h1>
        <p className="mt-1 text-sm text-muted-foreground">
          DNS records needed for email delivery. Add these at your DNS provider.
        </p>
      </div>
      {copyError && (
        <div className="rounded-md bg-amber-500/10 px-4 py-3 text-sm text-amber-400">{copyError}</div>
      )}

      {loadError && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{loadError}</div>
      )}

      {/* Domain selector */}
      {domains.length === 0 ? loadError ? null : (
        <div className="rounded-lg border border-dashed border-border bg-card px-6 py-12 text-center">
          <Mail size={32} className="mx-auto mb-3 text-muted-foreground" />
          <p className="text-sm font-medium text-card-foreground">No domains yet</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Add a domain on the <RouterLink to="/domains" className="text-blue-400 hover:underline">Domains page</RouterLink> to generate the DNS records you need for email.
          </p>
        </div>
      ) : (
        <div className="space-y-2">
          <div className="flex items-center gap-3">
            <label htmlFor="email-domain" className="text-sm text-muted-foreground">Domain</label>
            <select
              id="email-domain"
              value={selectedDomain}
              onChange={e => setSelectedDomain(e.target.value)}
              className="rounded-md border border-border bg-card px-3 py-2 text-sm text-foreground outline-none focus:border-blue-500"
            >
              {domains.map(d => <option key={d.host} value={d.host}>{d.host}</option>)}
            </select>
          </div>
          <p className="text-xs text-muted-foreground">
            Pick the apex (e.g. <code className="font-mono">example.com</code>, not <code className="font-mono">www.example.com</code>): the MX, SPF and DMARC records belong there.
          </p>
        </div>
      )}

      {domains.length > 0 && <>
      {/* Info banner */}
      <div className="rounded-lg border border-border bg-card p-5 text-sm">
        <div className="mb-1 flex items-center gap-2 text-base font-semibold text-foreground">
          <Mail size={16} className="text-muted-foreground" /> UWAS does not include a mail server
        </div>
        <p className="text-sm text-muted-foreground">
          For email, install <strong>Postfix + Dovecot</strong> or use an external service
          (Gmail SMTP, SendGrid, Mailgun). The DNS records below are needed regardless of your mail setup.
        </p>
      </div>

      {/* DNS Records table */}
      <div className="overflow-x-auto rounded-lg border border-border bg-card">
        <table className="w-full text-sm">
          <thead>
            <tr className="border-b border-border text-left text-xs text-muted-foreground">
              <th className="px-4 py-3 font-medium">Type</th>
              <th className="hidden px-4 py-3 font-medium md:table-cell">Name</th>
              <th className="px-4 py-3 font-medium">Value</th>
              <th className="hidden px-4 py-3 font-medium lg:table-cell">Priority</th>
              <th className="w-10 px-4 py-3"><span className="sr-only">Copy</span></th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {records.map((r, i) => (
              <tr key={i} className="align-top hover:bg-accent/40">
                <td className="px-4 py-3">
                  <span className="text-sm font-medium text-foreground">{r.type}</span>
                  <p className="mt-0.5 text-xs text-muted-foreground lg:hidden">{r.priority}</p>
                </td>
                <td className="hidden break-all px-4 py-3 font-mono text-xs text-card-foreground md:table-cell">{r.name}</td>
                <td className="px-4 py-3">
                  <p className="mb-1 break-all font-mono text-xs text-muted-foreground md:hidden">{r.name}</p>
                  <code className="select-all break-all font-mono text-xs text-foreground">{r.value}</code>
                  <p className="mt-1 text-xs text-muted-foreground">{r.description}</p>
                </td>
                <td className="hidden px-4 py-3 text-xs text-muted-foreground lg:table-cell">{r.priority}</td>
                <td className="px-4 py-3">
                  <button onClick={() => copy(r.value, `r-${i}`)} title={`Copy ${r.type} value`} aria-label={`Copy ${r.type} value`} className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground">
                    {copied === `r-${i}` ? <Check size={16} className="text-emerald-400" /> : <Copy size={16} />}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {/* Mail server options */}
      <div className="rounded-lg border border-border bg-card p-5">
        <h2 className="mb-3 text-base font-semibold text-foreground">Mail server options</h2>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {[
            { name: 'Postfix + Dovecot', desc: 'Self-hosted, full control', cmd: 'apt install postfix dovecot-imapd' },
            { name: 'Mail-in-a-Box', desc: 'All-in-one mail server', cmd: 'curl -s https://mailinabox.email/setup.sh | sudo bash' },
            { name: 'External SMTP', desc: 'Gmail, SendGrid, Mailgun', cmd: 'No server install needed: configure the app to use SMTP relay' },
          ].map(opt => (
            <div key={opt.name} className="rounded-md bg-background p-3">
              <p className="text-sm font-medium text-foreground">{opt.name}</p>
              <p className="mb-2 text-xs text-muted-foreground">{opt.desc}</p>
              <code className="block select-all break-words rounded bg-card px-2 py-1 font-mono text-xs text-muted-foreground">{opt.cmd}</code>
            </div>
          ))}
        </div>
      </div>

      {/* Testing link */}
      <div className="flex flex-wrap items-center gap-1 text-sm text-muted-foreground">
        Test your email config:
        <a href="https://mxtoolbox.com" target="_blank" rel="noopener noreferrer" className="text-blue-400 hover:underline flex items-center gap-0.5">
          MXToolbox <ExternalLink size={12} />
        </a>
        <span className="mx-1">|</span>
        <a href="https://mail-tester.com" target="_blank" rel="noopener noreferrer" className="text-blue-400 hover:underline flex items-center gap-0.5">
          Mail-tester <ExternalLink size={12} />
        </a>
      </div>
      </>}
    </div>
  );
}
