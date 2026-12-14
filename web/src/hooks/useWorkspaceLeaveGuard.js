import { useEffect } from 'react';

export function workspaceHasUnsavedChanges() {
  return !window.dispatchEvent(new Event('router:before-workspace-switch', { cancelable: true }));
}

export default function useWorkspaceLeaveGuard(dirty) {
  useEffect(() => {
    if (!dirty) return;
    const preventSwitch = (event) => event.preventDefault();
    window.addEventListener('router:before-workspace-switch', preventSwitch);
    return () => window.removeEventListener('router:before-workspace-switch', preventSwitch);
  }, [dirty]);
}
