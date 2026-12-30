import React, { useEffect, useState } from 'react';
import { api } from '../api';
import { formatFriendlyError } from '../downloadHelpers';
import { InterfacesView } from './InterfacesView';
import { InterfaceOverview, Job, RoutingStatus, Settings } from '../types';

interface Props {
  job: Job;
  settings: Settings | null;
  routingStatus: RoutingStatus | null;
  onRefresh: () => void;
}

/** Says why a transfer is waiting or stopped, with at most one suggested fix. */
export const TransferDiagnostic: React.FC<Props> = ({ job, settings, routingStatus, onRefresh }) => {
  const [now, setNow] = useState(() => Date.now() / 1000);
  const [network, setNetwork] = useState<InterfaceOverview[] | null>(null);
  const [current, setCurrent] = useState<Settings | null>(null);
  const [route, setRoute] = useState<RoutingStatus | null>(null);
  const [failure, setFailure] = useState('');
  const waiting = job.status === 'waiting_network';

  useEffect(() => {
    if (!waiting) return;
    setNow(Date.now() / 1000);
    const timer = window.setInterval(() => setNow(Date.now() / 1000), 1000);
    return () => window.clearInterval(timer);
  }, [waiting, job.next_retry_at]);

  if (!network && !waiting && job.status !== 'failed') return null;

  const adaptersOff = (job.error || '').includes('adapters are turned off');
  const bypassing =
    waiting &&
    job.attempt_route?.effective_mode === 'direct_multi_nic' &&
    Boolean(routingStatus?.vpn_adapter_name || routingStatus?.system_proxy_url);
  const cause = formatFriendlyError(job.error) || 'No usable connection.';
  const left = Math.ceil((job.next_retry_at || 0) - now);

  const openNetwork = async () => {
    setFailure('');
    try {
      const [data, fresh] = await Promise.all([api.getInterfaces(), api.getSettings()]);
      setCurrent(fresh);
      setRoute(data.routing_status ?? null);
      setNetwork(data.interfaces);
    } catch {
      setFailure('Could not load Network Settings. Please try again.');
    }
  };

  return (
    <div role="status" className="shrink-0 rounded-xl border border-warn/30 bg-warn/10 px-3 py-2 text-[11px] space-y-1">
      <div className="text-fg break-words">{cause}</div>
      {bypassing && (
        <div>A VPN or proxy is active. {settings?.routing_mode === 'direct_multi_nic'
          ? 'Try VPN / Proxy in Network Settings.'
          : 'The last attempt used Direct. The next attempt uses your current settings.'}</div>
      )}
      {waiting && (
        <div className="text-fg3">
          {left > 0 ? `Next try in ${left} s.` : 'Trying again now…'} Downloaded data is kept.
        </div>
      )}
      {failure && <div className="text-bad">{failure}</div>}
      {(adaptersOff || bypassing || cause.includes('adapter byte cap')) && (
        <button type="button" className="btn" onClick={openNetwork}>Open Network Settings</button>
      )}
      {network && (
        <div role="dialog" aria-label="Network Settings" aria-modal="true"
          className="fixed inset-0 z-50 overflow-auto bg-canvas p-4 text-fg">
          <div className="mb-3 flex items-center justify-between gap-2">
            <span>Network settings apply to all downloads. Retry failed downloads after making changes.</span>
            <button type="button" className="btn" onClick={() => { setNetwork(null); onRefresh(); }}>Done</button>
          </div>
          <InterfacesView interfaces={network} settings={current} routingStatus={route}
            onSettingsSaved={setCurrent} onRefresh={openNetwork} />
        </div>
      )}
    </div>
  );
};
