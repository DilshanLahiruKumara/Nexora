import { useCallback, useEffect, useState } from 'react';
import { api, bootstrapSessionToken, connectTelemetryWS } from './api';
import { SpeedPoint } from './components/SpeedGraph';
import {
  CategoryRule,
  DetectedMedia,
  DownloadQueue,
  InterfaceOverview,
  Job,
  PoliteTelemetry,
  Recipe,
  RoutingStatus,
  Settings,
  TorrentSnapshot,
  UpdateStatus,
} from './types';

/** Daemon state for the dashboard: initial REST load, then live telemetry. */
export function useDaemon() {
  const [connected, setConnected] = useState(false);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [detectedMedia, setDetectedMedia] = useState<DetectedMedia[]>([]);
  const [torrents, setTorrents] = useState<TorrentSnapshot[]>([]);
  const [queues, setQueues] = useState<DownloadQueue[]>([]);
  const [categories, setCategories] = useState<CategoryRule[]>([]);
  const [interfaces, setInterfaces] = useState<InterfaceOverview[]>([]);
  const [routingStatus, setRoutingStatus] = useState<RoutingStatus | null>(null);
  const [recipes, setRecipes] = useState<Recipe[]>([]);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [polite, setPolite] = useState<PoliteTelemetry | null>(null);
  const [speedHistory, setSpeedHistory] = useState<SpeedPoint[]>([]);
  const [updateStatus, setUpdateStatus] = useState<UpdateStatus | null>(null);

  const reload = useCallback(async () => {
    bootstrapSessionToken();
    try {
      const [jRes, iRes, rRes, sRes, mRes, cRes, qRes, tRes, uRes] = await Promise.all([
        api.getJobs(),
        api.getInterfaces(),
        api.getRecipes(),
        api.getSettings(),
        api.getDetectedMedia(),
        api.getCategories(),
        api.getQueues(),
        api.getTorrents(),
        api.getUpdateStatus().catch(() => null),
      ]);
      setJobs(jRes.jobs || []);
      setInterfaces(iRes.interfaces || []);
      if (iRes.routing_status) setRoutingStatus(iRes.routing_status);
      setRecipes(rRes.recipes || []);
      setSettings(sRes);
      setDetectedMedia(mRes.media || []);
      setCategories(cRes.categories || []);
      setQueues(qRes.queues || []);
      setTorrents(tRes.torrents || []);
      if (uRes) setUpdateStatus(uRes);
    } catch {
      // handled gracefully via reconnect
    }
  }, []);

  useEffect(() => {
    reload();
    return connectTelemetryWS(
      (frame) => {
        setJobs((previous) => {
          const byId = new Map(previous.map((job) => [job.id, job]));
          return (frame.jobs || []).map((job) => {
            const old = byId.get(job.id);
            return old && JSON.stringify(old) === JSON.stringify(job) ? old : job;
          });
        });
        setInterfaces(frame.interfaces || []);
        if (frame.routing_status) setRoutingStatus(frame.routing_status);
        setPolite(frame.polite || null);
        setSettings(frame.settings || null);
        if (frame.media) setDetectedMedia(frame.media);
        if (frame.torrents) setTorrents(frame.torrents);
        if (frame.queues) setQueues(frame.queues);
        if (frame.categories) setCategories(frame.categories);
        if (frame.update) setUpdateStatus(frame.update);
        setSpeedHistory((prev) =>
          [
            ...prev,
            {
              ts: frame.timestamp,
              totalBps: frame.total_speed_bps || 0,
              perIface: frame.interface_speeds || {},
              rttMs: frame.polite?.current_rtt_ms || 0,
            },
          ].slice(-60)
        );
      },
      setConnected
    );
  }, [reload]);

  return {
    connected,
    jobs,
    detectedMedia,
    torrents,
    queues,
    categories,
    interfaces,
    routingStatus,
    recipes,
    settings,
    setSettings,
    polite,
    speedHistory,
    updateStatus,
    setUpdateStatus,
    reload,
  };
}
