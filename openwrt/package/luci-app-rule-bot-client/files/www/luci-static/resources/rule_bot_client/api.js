'use strict';
'require rpc';
'require fs';
'require request';
'require ui';
'require baseclass';

function declare(method, params) {
	return rpc.declare({ object: 'luci.rule_bot_client', method: method, params: params, reject: true });
}

const calls = {
	config: declare('config'),
	configEdit: declare('config_edit'),
	status: declare('status'),
	probe: declare('probe', [ 'id' ]),
	domains: declare('domains', [ 'query', 'offset', 'limit' ]),
	logs: declare('logs'),
	upgrade: declare('upgrade'),
	updateStatus: declare('update_status'),
	updateCheck: declare('update_check'),
	updateConfig: declare('update_config', [ 'enabled' ]),
	updateStart: declare('update_start'),
	save: declare('save', [ 'payload' ]),
	clear: declare('clear', [ 'confirm' ]),
	restoreUpload: declare('restore_upload', [ 'id' ]),
	service: declare('service', [ 'action' ])
};

function checked(promise) {
	return Promise.resolve(promise).then(function(result) {
		if (!result || typeof result !== 'object')
			throw new Error(_('Rule-Bot Client backend error'));
		if (result.ok === false) {
			const error = new Error(_('Operation failed'));
			error.detail = result.error || _('Rule-Bot Client backend error');
			error.code = result.error_code || 'backend_error';
			throw error;
		}
		return result;
	});
}

function errorNodes(error) {
	const summary = (error && error.message) || _('Operation failed');
	const detail = error && error.detail;
	const nodes = [ E('p', {}, [ summary ]) ];
	if (detail && detail !== summary)
		nodes.push(E('pre', { style: 'white-space: pre-wrap; overflow-wrap: anywhere' }, [ detail ]));
	return nodes;
}

function detailNode(summary, detail) {
	return E('details', {}, [
		E('summary', {}, [ summary ]),
		E('pre', { style: 'white-space: pre-wrap; overflow-wrap: anywhere; max-height: 40vh; overflow: auto' }, [ String(detail) ])
	]);
}

function notifyError(error) {
	const message = E('div', {}, errorNodes(error));
	if (ui.addTimeLimitedNotification)
		ui.addNotification(null, message, 'error');
	else
		ui.addNotification(null, message, 0, 'error');
}

function download(filename, content, mime) {
	const blob = new Blob([ content ], { type: mime });
	const url = URL.createObjectURL(blob);
	const anchor = E('a', { href: url, download: filename });
	document.body.appendChild(anchor);
	anchor.click();
	anchor.remove();
	setTimeout(function() { URL.revokeObjectURL(url); }, 1000);
}

return baseclass.extend({
	notifyError: notifyError,
	errorNodes: errorNodes,
	detailNode: detailNode,
	download: download,
	config: function() { return checked(calls.config()); },
	configEdit: function() { return checked(calls.configEdit()); },
	status: function() { return checked(calls.status()); },
	probe: function(id) { return checked(calls.probe(id)); },
	domains: function(query, offset, limit) { return checked(calls.domains(query || '', offset || 0, limit || 100)); },
	exportDomains: function() { return checked(fs.exec_direct('/usr/libexec/rule-bot-client-openwrt', [ 'export' ], 'json')); },
	logs: function() { return checked(calls.logs()); },
	backup: function() { return checked(fs.exec_direct('/usr/libexec/rule-bot-client-openwrt', [ 'backup_download' ], 'json')); },
	upgrade: function() { return checked(calls.upgrade()); },
	updateStatus: function() { return checked(calls.updateStatus()); },
	updateCheck: function() { return checked(calls.updateCheck()); },
	updateConfig: function(enabled) { return checked(calls.updateConfig(enabled)); },
	updateStart: function() { return checked(calls.updateStart()); },
	save: function(payload) { return checked(calls.save(payload)); },
	clear: function() { return checked(calls.clear('CLEAR')); },
	restore: async function(file) {
		if (file.size > 4 * 1024 * 1024)
			throw new Error(_('Backup exceeds 4 MiB'));
		const id = Array.from(crypto.getRandomValues(new Uint8Array(8)), byte => byte.toString(16).padStart(2, '0')).join('');
		const data = new FormData();
		data.append('sessionid', rpc.getSessionID());
		data.append('filename', '/var/run/rule-bot-client/rpc/restore-' + id + '.tgz');
		data.append('filedata', file);
		const response = await request.post(L.env.cgi_base + '/cgi-upload', data, { timeout: 0 });
		const result = response.json();
		if (!response.ok || result.failure || result.size !== file.size)
			throw new Error(result.message || _('Upload failed'));
		return checked(calls.restoreUpload(id));
	},
	service: function(action) { return checked(calls.service(action)); }
});
