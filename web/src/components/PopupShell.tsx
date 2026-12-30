import React, { useCallback, useEffect, useState } from 'react';
import { api, bootstrapSessionToken, connectTelemetryWS } from '../api';
import { nativeResize } from '../native';
import {
  CategoryRule,
  Job,
  PendingConfirmation,
  Recipe,
  RoutingStatus,
  Settings,
} from '../types';
import { CapturePopupView } from './CapturePopupView';
import { CompletePopupView } from './CompletePopupView';
import { TransferPopupView } from './TransferPopupView';

export type PopupViewKind = 'capture' | 'transfer' | 'complete';

interface Props {
  initialView: PopupViewKind;
  initialId: string;
}

export const PopupShell: React.FC<Props> = ({ initialView, initialId }) => {
  const [view, setView] = useState<PopupViewKind>(initialView);
  const [targetId, setTargetId] = useState<string>(initialId);

  const [jobs, setJobs] = useState<Job[]>([]);
  const [pendingConfs, setPendingConfs] = useState<PendingConfirmation[]>([]);
  const [categories, setCategories] = useState<CategoryRule[]>([]);
  const [recipes, setRecipes] = useState<Recipe[]>([]);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [routingStatus, setRoutingStatus] = useState<RoutingStatus | null>(null);

  const loadMeta = useCallback(async () => {
    bootstrapSessionToken();
    try {
      const [jRes, cRes, rRes, sRes, iRes] = await Promise.all([
        api.getJobs(),
        api.getCategories(),
        api.getRecipes(),
        api.getSettings(),
        api.getInterfaces(),
      ]);
      setJobs(jRes.jobs || []);
      setCategories(cRes.categories || []);
      setRecipes(rRes.recipes || []);
      setSettings(sRes);
      if (iRes.routing_status) setRoutingStatus(iRes.routing_status);
    } catch {
      // handled gracefully via WS
    }
  }, []);

  useEffect(() => {
    loadMeta();
    const disconnect = connectTelemetryWS(
      (frame) => {
        setJobs(frame.jobs || []);
        if (frame.categories) setCategories(frame.categories);
        if (frame.settings) setSettings(frame.settings);
        if (frame.routing_status) setRoutingStatus(frame.routing_status);
        if (frame.pending_confirmations) setPendingConfs(frame.pending_confirmations);
      },
      () => {}
    );
    return disconnect;
  }, [loadMeta]);

  const handleCaptureStarted = async (job: Job) => {
    setJobs((prev) => [job, ...prev.filter((j) => j.id !== job.id)]);
    setTargetId(job.id);
    setView('transfer');
    await nativeResize(580, 430);
  };

  const handleTransferCompleted = async (job: Job) => {
    setTargetId(job.id);
    setView('complete');
    void window.nexoraCompleted?.();
    await nativeResize(540, 340);
  };

  if (view === 'capture') {
    const pendingWS = pendingConfs.find((p) => p.id === targetId) || null;
    return (
      <CapturePopupView
        pendingId={targetId}
        pendingFromWS={pendingWS}
        categories={categories}
        recipes={recipes}
        settings={settings}
        routingStatus={routingStatus}
        onStarted={handleCaptureStarted}
        onCategoriesChanged={loadMeta}
      />
    );
  }

  const activeJob = jobs.find((j) => j.id === targetId) || null;

  if (view === 'complete') {
    return (
      <CompletePopupView
        job={activeJob}
        settings={settings}
        acknowledgeTransfer={initialView !== 'complete'}
        onSettingsUpdated={setSettings}
      />
    );
  }

  return (
    <TransferPopupView
      job={activeJob}
      settings={settings}
      routingStatus={routingStatus}
      onCompleted={handleTransferCompleted}
      onRefresh={loadMeta}
    />
  );
};
