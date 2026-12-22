import React from 'react';
import ReactDOM from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import App from './App';
import { redeemSigninFromLocation, watchSigninHash } from './lib/signin';

import '@wordpress/components/build-style/style.css';
import '@wordpress/dataviews/build-style/style.css';
import '@automattic/agenttic-ui/index.css';
import './styles/app.css';

watchSigninHash();

// A sign-in link is redeemed before the first render, so App starts with the
// saved connection and StrictMode can't run the exchange twice.
void redeemSigninFromLocation().then((signin) => {
  ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      <BrowserRouter>
        <App signinFailed={signin === 'failed'} />
      </BrowserRouter>
    </React.StrictMode>,
  );
});
