#!/bin/bash

export PORT=1234
export DATA_PATH=data/remote_records.json
export API_KEY=""

mkdir -p data

echo "Starting qqsg-server on port $PORT ..."
./qqsg-server
