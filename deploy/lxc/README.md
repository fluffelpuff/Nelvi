# Historical LXC deployment

Standalone LXC Docker deployment is not a supported Nelvi architecture.
Use the native Go host manager (`./nelvi.sh install`, `./nelvi.sh update`).
The owned inner daemon is mandatory. Do not start the Nelvi Compose stack
against a separate daemon. Historical release records remain unchanged.
