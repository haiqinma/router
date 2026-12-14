export const workspaceHomes = {
  user: '/workspace/entry',
  admin: '/admin/dashboard',
};

export function rememberWorkspace(userId, workspace) {
  if (!userId) return;
  const key = 'router.workspace.' + userId;
  try {
    if (workspace === 'admin') localStorage.setItem(key, workspace);
    else localStorage.removeItem(key);
  } catch {
    // Navigation also works when browser storage is unavailable.
  }
}

export function preferredWorkspaceHome(user) {
  try {
    if (user?.id && Number(user.role) >= 10 &&
        localStorage.getItem('router.workspace.' + user.id) === 'admin') {
      return workspaceHomes.admin;
    }
  } catch {
    // Start in the personal workspace when no preference can be read.
  }
  return workspaceHomes.user;
}
