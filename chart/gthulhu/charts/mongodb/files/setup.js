// Runs in the MongoDB container after every start, see the postStart hook in statefulset.yaml.
// It initializes a new database, and makes the root account match the Secret in an existing one.
// It changes nothing if both already match.
const env = process.env;
const key = require('fs').readFileSync('/etc/mongo-keyfile/keyfile', 'utf8').replace(/\s/g, '');

function connect(host) {
  return new Mongo(`mongodb://${host}/?directConnection=true`);
}

function canSignIn(host, user, password) {
  try {
    connect(host).getDB('admin').auth(user, password);
    return true;
  } catch (e) {
    if (e.codeName === 'AuthenticationFailed') return false;
    throw e;
  }
}

// Members of a replica set identify themselves with the keyfile. Signing in this way works for a new
// database and doesn't need the password that an existing one was created with.
function signInAsMember(host) {
  const member = connect(host);
  member.getDB('local').auth('__system', key);
  return member.getDB('admin');
}

let host = 'localhost:27017';
let admin = signInAsMember(host);
try {
  admin.adminCommand({ replSetGetStatus: 1 });
} catch (e) {
  if (e.codeName !== 'NotYetInitialized') throw e;
  admin.adminCommand({ replSetInitiate: { _id: env.MONGO_REPLICA_SET, members: [{ _id: 0, host: env.MONGO_MEMBER_HOST }] } });
  print('Replica set initiated');
}

print('Waiting for the primary...');
for (;;) {
  const hello = admin.hello();
  if (hello.isWritablePrimary) break;
  if (hello.primary && hello.primary !== hello.me) {
    host = hello.primary;
    admin = signInAsMember(host);
  }
  sleep(1000);
}

const user = env.MONGO_ROOT_USERNAME;
const password = env.MONGO_ROOT_PASSWORD;
if (admin.getUser(user) === null) {
  admin.createUser({ user, pwd: password, roles: [{ role: 'root', db: 'admin' }] });
  print('Root account created');
} else if (!canSignIn(host, user, password)) {
  admin.updateUser(user, { pwd: password });
  print('Root account updated to the password in the Secret');
}

// Earlier charts created this account with a fixed password. It is still there if the username changed.
if (user !== 'admin' && canSignIn(host, 'admin', 'changeme')) {
  admin.updateUser('admin', { pwd: require('crypto').randomBytes(32).toString('hex') });
  print('The account "admin" no longer has the sample password');
}
print('MongoDB is set up');
