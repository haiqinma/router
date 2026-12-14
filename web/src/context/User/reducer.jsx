export const reducer = (state, action) => {
  switch (action.type) {
    case 'cachedLogin':
      if (state.verified && state.user?.id === action.payload.id) return state;
      return { user: action.payload, verified: false };
    case 'verificationFailed':
      return { ...state, verificationFailed: true };
    case 'verificationPending':
      return { ...state, verificationFailed: false };
    case 'login':
      return {
        ...state,
        user: action.payload,
        verified: true,
        verificationFailed: false,
      };
    case 'logout':
      return {
        ...state,
        user: undefined,
        verified: false
      };

    default:
      return state;
  }
};

export const initialState = {
  user: undefined
};
