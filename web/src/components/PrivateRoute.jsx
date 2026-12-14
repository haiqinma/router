import { useEffect, useState } from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import { buildLoginPath } from '../helpers/authRedirect';
import { readUserFromStorage } from '../helpers/utils';

function PrivateRoute({ children }) {
  const location = useLocation();
  const [userId] = useState(() => readUserFromStorage()?.id);

  useEffect(() => {
    if (!userId) return;

    // Protected pages keep account-specific data in component state. A change
    // of account in another tab requires a fresh page, even at the same URL.
    const syncAccount = () => {
      const currentId = readUserFromStorage()?.id;
      if (currentId === userId) return;
      if (currentId) window.location.reload();
      else window.location.replace(buildLoginPath(window.location));
    };
    const onStorage = (event) => {
      if (event.storageArea === localStorage &&
          (event.key === 'user' || event.key === null)) {
        syncAccount();
      }
    };
    window.addEventListener('storage', onStorage);
    window.addEventListener('pageshow', syncAccount);
    return () => {
      window.removeEventListener('storage', onStorage);
      window.removeEventListener('pageshow', syncAccount);
    };
  }, [userId]);

  if (!userId) return <Navigate to={buildLoginPath(location)} replace />;
  return children;
}

export { PrivateRoute };
