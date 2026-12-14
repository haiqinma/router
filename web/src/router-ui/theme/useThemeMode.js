import { useCallback, useSyncExternalStore } from 'react';
import {
  applyThemeMode,
  cycleToOppositeThemeMode,
  persistThemeMode,
  getThemeMode,
  subscribeThemeMode,
} from './store';

// React entry point. Components that need to render a toggle read this hook;
// everyone else reads `getActiveChartTheme()` at render time (no hook needed).
export const useThemeMode = () => {
  const mode = useSyncExternalStore(subscribeThemeMode, getThemeMode, () => 'light');

  const setModeExplicit = useCallback((next) => {
    const normalized = applyThemeMode(next);
    persistThemeMode(normalized);
  }, []);

  const toggle = useCallback(() => {
    setModeExplicit(cycleToOppositeThemeMode(getThemeMode()));
  }, [setModeExplicit]);

  return { mode, toggle, setMode: setModeExplicit };
};

export default useThemeMode;
